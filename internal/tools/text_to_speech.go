// Package tools — text_to_speech (P2-8b): text-to-speech via a
// LOCAL synthesizer.
//
// The tool is OFF unless config sets text_to_speech.enabled:
// true (explicit toggle, owner order 2026-12-11 — an absent
// section and an absent enabled field both mean OFF). While
// off the tool stays registered and catalogued (deferred —
// only its catalog line costs tokens per call) and every call
// returns a clear "disabled" error without exec'ing anything.
// Enabling is explicit operator config, exactly like
// image_generate (P2-8a), even though the local backends spend
// no money: it execs a binary and writes a file, so it is
// opt-in, never a surprise on deploy.
//
// Backends, all local: "indic" (default) is Indic Tiny TTS
// Bengali — a local ONNX model run through its TinyTTSOnnx
// Python runtime (numpy + onnxruntime, no torch), 24 kHz mono
// WAV, female/male voices; "flite" is ffmpeg's flite filter,
// kept as the emergency fallback; "local" is a configured
// custom command (or flite when none is set). No provider
// /audio/speech backend: with working free local paths, a
// spend-bearing surface would be gold-plating.
//
// Injection safety: the command is an argv array exec'd directly
// — never a shell string. The user text is NEVER in argv: it is
// written to a 0600 text file in a private scratch dir and also
// fed on stdin, so a synthesizer can take it either way
// ({textfile} placeholder, or stdin like piper). The only
// substitutions into argv are our own generated paths
// ({textfile}, {output}) and the voice name, which is
// pattern-validated ([A-Za-z0-9_-]) before it can reach the
// ffmpeg filter string. For the default ffmpeg command the
// textfile is referenced by the relative name text.txt with the
// scratch dir as cwd, so no user-influenced path ever enters
// the filter graph string.
//
// Delivery: the WAV is saved to a MEDIA-sendable directory
// (default ~/Music/orion-generated — the audio analogue of
// image_generate's ~/Pictures/orion-generated; .wav routes to
// Telegram sendAudio in internal/messaging/media.go) and the
// result carries the path plus a MEDIA: line. A configured
// output dir under a MEDIA-denylisted directory is refused
// before the synthesizer runs (the F-A24-4 stranded-file
// pattern). The output must really be a WAV (RIFF/WAVE magic)
// and within the size cap, or it is deleted and the call fails
// — a synthesizer that wrote junk never produces a MEDIA line.
package tools

import (
	"context"
	"crypto/rand"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
	"time"
	"unicode/utf8"

	"github.com/irfan/orion/internal/launchargs"
	"github.com/irfan/orion/internal/model"
	"github.com/irfan/orion/internal/permissions"
)

func init() {
	RegisterFactory("text_to_speech", func(deps ToolDeps) (Tool, error) {
		tool := newTextToSpeechTool(deps.TTS)
		tool.media = deps.Media
		return tool, nil
	})
}

// TTSDeps is the resolved local synthesizer the app hands the
// tool through ToolDeps (converted from config; this package
// does not import config). Enabled false — the zero value —
// means text-to-speech is OFF. Backend is "indic" (default),
// "flite" or "local". Voice empty means the backend default
// (female for indic, kal otherwise). ModelDir/Python locate
// the Indic model and its Python runtime. Command, when set,
// overrides the synthesizer with an argv template with
// {textfile}/{output}/{voice} placeholders (config validation
// has already required {output} and rejected unknown
// placeholders). OutputDir empty means the default
// ~/Music/orion-generated.
type TTSDeps struct {
	Enabled   bool
	Backend   string
	Voice     string
	ModelDir  string
	Python    string
	Command   []string
	OutputDir string
}

const (
	// maxTTSTextRunes bounds one utterance. At flite's pace
	// (~13 chars/sec in the laptop smoke test) 2000 runes is
	// roughly 2.5 minutes of audio and ~2.5 MiB of 8 kHz WAV —
	// a long voice message, well under the 50 MiB MEDIA cap.
	// Longer text is split by the model across calls.
	maxTTSTextRunes = 2000
	// maxTTSOutputBytes caps the produced WAV at the MEDIA cap:
	// a file larger than that could never be delivered anyway.
	maxTTSOutputBytes = 50 << 20
	// defaultTTSVoice is ffmpeg flite's own default voice.
	defaultTTSVoice = "kal"
	// defaultIndicVoice is the Bengali model's default voice.
	defaultIndicVoice = "female"
	// indicSampleRate is the Indic model's output rate; the
	// tool verifies it so a wrong backend/model can never
	// silently deliver mislabelled audio.
	indicSampleRate = 24000
)

// ttsTimeout bounds one synthesis. Local synthesis of a bounded
// text is seconds; the cap exists so a wedged synthesizer
// cannot hang the turn (the step context remains the outer
// bound). A var so tests can shrink it. The Indic backend gets
// indicTTSTimeout instead: model load plus a maximum-length
// Bengali utterance at ~3.7x real-time (laptop measurement)
// needs more headroom than flite.
var ttsTimeout = 60 * time.Second
var indicTTSTimeout = 180 * time.Second

// ttsVoicePattern is the only voice shape passed through: it
// keeps the voice safe inside the ffmpeg filter string and as
// a plain argv element for custom commands. Anything else is
// invalid_args, never a synthesizer error to decode.
var ttsVoicePattern = regexp.MustCompile(`^[A-Za-z0-9_-]{1,32}$`)

// ValidTTSVoice reports whether voice is a safe voice name.
// Config validation applies the same rule at load time with a
// mirrored pattern (config cannot import tools): keep
// internal/config's ttsVoicePattern in sync with this one.
func ValidTTSVoice(voice string) bool { return ttsVoicePattern.MatchString(voice) }

type textToSpeechTool struct {
	deps TTSDeps
	// media is the MEDIA delivery policy the result's MEDIA:
	// line is validated against before it is promised (M-J2,
	// the J1 screenshot pattern). Zero (unwired) keeps the
	// previous behaviour.
	media MediaDeps
}

// SpeechSynthesizer is the exported synthesis seam for the
// Telegram voice-reply pipeline (M-J2): the same gated local
// synthesizer as the text_to_speech tool, without the tool
// result formatting. It is OFF unless the deps enable it —
// constructing one never enables synthesis.
type SpeechSynthesizer struct {
	tool *textToSpeechTool
}

// NewSpeechSynthesizer builds the seam from resolved deps.
func NewSpeechSynthesizer(deps TTSDeps, media MediaDeps) *SpeechSynthesizer {
	tool := newTextToSpeechTool(deps)
	tool.media = media
	return &SpeechSynthesizer{tool: tool}
}

// Enabled reports whether config enables synthesis.
func (s *SpeechSynthesizer) Enabled() bool {
	return s != nil && s.tool != nil && s.tool.deps.Enabled
}

// Synthesize speaks one chunk (at most maxTTSTextRunes runes)
// with the configured voice and returns the saved WAV path;
// cleanup removes it after delivery. The caller bounds the
// whole reply with ctx (the per-synthesis timeout still
// applies inside).
func (s *SpeechSynthesizer) Synthesize(ctx context.Context, text string) (string, func(), error) {
	if !s.Enabled() {
		return "", nil, fmt.Errorf("text-to-speech is disabled: set \"enabled\": true in the text_to_speech section of ~/.orion/config.json to enable it (backend %s is configured)", s.tool.backend())
	}
	text = strings.TrimSpace(text)
	if text == "" {
		return "", nil, fmt.Errorf("text must not be empty: give the words to speak")
	}
	if n := utf8.RuneCountInString(text); n > maxTTSTextRunes {
		return "", nil, fmt.Errorf("text is %d characters, over the %d limit: shorten it or split it across calls", n, maxTTSTextRunes)
	}
	voice, err := s.tool.resolveVoice("")
	if err != nil {
		return "", nil, err
	}
	outDir, err := resolveMediaOutputDir(s.tool.deps.OutputDir, []string{"Music", "orion-generated"}, "audio", "text_to_speech.output_dir")
	if err != nil {
		return "", nil, err
	}
	path, _, _, err := s.tool.synthesize(ctx, text, voice, outDir)
	if err != nil {
		return "", nil, err
	}
	return path, func() { _ = os.Remove(path) }, nil
}

func newTextToSpeechTool(deps TTSDeps) *textToSpeechTool {
	return &textToSpeechTool{deps: deps}
}

func (t *textToSpeechTool) Name() string { return "text_to_speech" }

// RiskClass declares the tool destructive: it execs a local
// binary and writes a file — the shell_exec/file_write class,
// not network (the local backend sends nothing off-machine;
// if an operator configures a network synthesizer as the
// command, that is their explicit config, and the approval
// prompt still applies). Gated turns (Telegram, CLI run/chat)
// prompt for approval, plan mode refuses it, and the child
// registry excludes it entirely.
func (t *textToSpeechTool) RiskClass() permissions.Class { return permissions.ClassDestructive }

func (t *textToSpeechTool) Description() string {
	return "Convert text to spoken audio with the configured local speech synthesizer (Indic Tiny TTS Bengali by default) and save it as a WAV file; returns the saved file path. Send the audio to the user with a MEDIA:<path> line in your reply. Requires text_to_speech enabled in config; while disabled the tool reports so. One utterance per call, up to 2000 characters."
}

func (t *textToSpeechTool) Definition() model.ToolDefinition {
	return model.ToolDefinition{
		Name:        t.Name(),
		Description: t.Description(),
		Parameters: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"text": map[string]any{
					"type":        "string",
					"description": "The text to speak, up to 2000 characters.",
				},
				"voice": map[string]any{
					"type":        "string",
					"description": "Optional voice name for the synthesizer (default from config; Indic Bengali voices are female and male; ffmpeg flite voices include kal, kal16, slt, awb, rms).",
				},
			},
			"required": []string{"text"},
		},
	}
}

// Execute validates everything before exec (config, args,
// output dir), runs the synthesizer once with the text in a
// file + on stdin, validates the produced WAV, and returns
// the saved path with a MEDIA: line for the model to relay.
func (t *textToSpeechTool) Execute(ctx context.Context, args json.RawMessage) (string, error) {
	if !t.deps.Enabled {
		return "", &ToolError{Tool: t.Name(), Kind: "execution", Err: fmt.Errorf(
			"text-to-speech is disabled: set \"enabled\": true in the text_to_speech section of ~/.orion/config.json to enable it (backend %s is configured)", t.backend())}
	}
	var parsed struct {
		Text  string `json:"text"`
		Voice string `json:"voice"`
	}
	if err := json.Unmarshal(args, &parsed); err != nil {
		return "", &ToolError{Tool: t.Name(), Kind: "invalid_args", Err: fmt.Errorf("text must be a string: %v", err)}
	}
	text := strings.TrimSpace(parsed.Text)
	if text == "" {
		return "", &ToolError{Tool: t.Name(), Kind: "invalid_args", Err: fmt.Errorf("text must not be empty: give the words to speak")}
	}
	if n := utf8.RuneCountInString(text); n > maxTTSTextRunes {
		return "", &ToolError{Tool: t.Name(), Kind: "invalid_args", Err: fmt.Errorf("text is %d characters, over the %d limit: shorten it or split it across calls", n, maxTTSTextRunes)}
	}
	voice, err := t.resolveVoice(parsed.Voice)
	if err != nil {
		return "", &ToolError{Tool: t.Name(), Kind: "invalid_args", Err: err}
	}
	outDir, err := resolveMediaOutputDir(t.deps.OutputDir, []string{"Music", "orion-generated"}, "audio", "text_to_speech.output_dir")
	if err != nil {
		return "", &ToolError{Tool: t.Name(), Kind: "execution", Err: err}
	}

	start := time.Now()
	path, size, duration, err := t.synthesize(ctx, text, voice, outDir)
	if err != nil {
		return "", &ToolError{Tool: t.Name(), Kind: "execution", Err: err}
	}
	latency := time.Since(start)
	dur := ""
	if duration > 0 {
		dur = fmt.Sprintf(", %.1fs", duration.Seconds())
	}
	head := fmt.Sprintf("Speech audio saved to %s (WAV, %d bytes%s, voice %s, synthesized in %s).",
		path, size, dur, voice, latency.Round(time.Millisecond))
	// MEDIA sendability (M-J2): promise the MEDIA: line only
	// when the gateway would actually deliver it. When media
	// delivery is disabled, the output dir is outside
	// media_allow_dirs, or the file is over the MEDIA size
	// cap, the file stays saved for local use and the result
	// says so instead of promising a refused delivery.
	if note := t.mediaSendable(outDir, size); note != "" {
		return head + " " + note + " Do not put a MEDIA: line in your reply; tell the user the audio was saved locally but cannot be sent here.", nil
	}
	return head + fmt.Sprintf(" Send it to the user by putting this line in your reply:\nMEDIA:%s", path), nil
}

// resolveVoice picks the voice for one synthesis: the
// requested voice, else the configured one, else the backend
// default — pattern-validated before it can reach argv or the
// ffmpeg filter string.
func (t *textToSpeechTool) resolveVoice(requested string) (string, error) {
	voice := strings.TrimSpace(requested)
	if voice == "" {
		voice = strings.TrimSpace(t.deps.Voice)
	}
	if voice == "" {
		voice = defaultTTSVoice
		if t.backend() == "indic" && len(t.deps.Command) == 0 {
			voice = defaultIndicVoice
		}
	}
	if !ValidTTSVoice(voice) {
		return "", fmt.Errorf("voice %q is not a valid voice name (letters, digits, - and _ only)", voice)
	}
	if t.backend() == "indic" && len(t.deps.Command) == 0 && voice != "female" && voice != "male" {
		return "", fmt.Errorf("voice %q is not an Indic Bengali voice (choose female or male)", voice)
	}
	return voice, nil
}

// mediaSendable mirrors the gateway's MEDIA policy steps that
// can refuse the saved WAV (delivery enabled, media_allow_dirs,
// size cap), returning "" when sendable or the honest reason
// it is not. Unwired policy (Configured false) is sendable, as
// before. The denylist leg is already enforced on the output
// dir by resolveMediaOutputDir.
func (t *textToSpeechTool) mediaSendable(outDir string, size int64) string {
	if !t.media.Configured {
		return ""
	}
	if !t.media.Enabled {
		return "MEDIA delivery is disabled in config, so the audio cannot be sent to the user here (enable media delivery to allow it)."
	}
	if t.media.MaxBytes > 0 && size > t.media.MaxBytes {
		return fmt.Sprintf("The audio is %d bytes, over the configured MEDIA size cap of %d bytes, so it cannot be sent to the user here.", size, t.media.MaxBytes)
	}
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		// Fail closed (fix round 1 P3): sendability that
		// cannot be verified must not promise a MEDIA: line.
		return "The audio's sendability could not be verified (home directory unknown), so it cannot be promised to the user here."
	}
	if allowed, explicit := t.media.mediaDirAllowed(home, outDir); allowed {
		return ""
	} else if explicit {
		return fmt.Sprintf("The output dir %s is outside media_allow_dirs (%s), so MEDIA would refuse the audio: add %s to media_allow_dirs in ~/.orion/config.json to send speech audio to the user.", outDir, strings.Join(t.media.AllowDirs, ", "), outDir)
	}
	return fmt.Sprintf("The output dir %s is outside the allowed directories in default access mode, so MEDIA would refuse the audio: full access লাগবে (orion access-mode full), or add %s to media_allow_dirs in ~/.orion/config.json to send speech audio to the user.", outDir, outDir)
}

// lookPathInEnv1227 resolves name against env's PATH (the
// scrubbed + ~/.local/bin-augmented child env), not the daemon
// PATH exec.LookPath would use. A name containing a slash keeps
// exec.LookPath semantics (absolute, or relative to the daemon
// cwd, ErrDot included). Bare names search env PATH in order;
// empty and relative entries are skipped — never an implicit or
// explicit cwd (scratch/repo) lookup, the ErrDot shape LookPath
// refuses (relpath1238). First executable regular file wins
// (fifoexec1257: an executable FIFO/device/socket in an early
// PATH dir must not shadow the real binary later in PATH —
// secexec1256 shape; Stat follows symlinks, so a symlink to a
// regular binary still resolves).
func lookPathInEnv1227(name string, env []string) (string, error) {
	if strings.ContainsRune(name, '/') {
		return exec.LookPath(name)
	}
	pathVal := ""
	for _, kv := range env {
		if v, ok := strings.CutPrefix(kv, "PATH="); ok {
			pathVal = v
			break
		}
	}
	for _, dir := range filepath.SplitList(pathVal) {
		if !filepath.IsAbs(dir) {
			continue
		}
		candidate := filepath.Join(dir, name)
		info, err := os.Stat(candidate)
		if err == nil && info.Mode().IsRegular() && info.Mode().Perm()&0o111 != 0 {
			return candidate, nil
		}
	}
	return "", exec.ErrNotFound
}

// synthesize runs the synthesizer once and returns the final
// saved path. The synthesizer writes to a temp name inside the
// output dir; only a validated WAV is renamed to its final
// speech-*.wav name (0600), so a failed or junk synthesis
// leaves nothing behind.
func (t *textToSpeechTool) synthesize(ctx context.Context, text, voice, outDir string) (string, int64, time.Duration, error) {
	scratch, err := os.MkdirTemp("", "orion-tts-")
	if err != nil {
		return "", 0, 0, fmt.Errorf("create TTS scratch dir: %w", err)
	}
	defer os.RemoveAll(scratch)
	textPath := filepath.Join(scratch, "text.txt")
	if err := os.WriteFile(textPath, []byte(text), 0o600); err != nil {
		return "", 0, 0, fmt.Errorf("write TTS text file: %w", err)
	}

	var suffix [4]byte
	if _, err := rand.Read(suffix[:]); err != nil {
		return "", 0, 0, fmt.Errorf("name speech audio: %w", err)
	}
	stamp := time.Now().Format("20060102-150405")
	tmpPath := filepath.Join(outDir, ".speech-"+stamp+"-"+hex.EncodeToString(suffix[:])+".wav")
	finalPath := filepath.Join(outDir, "speech-"+stamp+"-"+hex.EncodeToString(suffix[:])+".wav")
	defer os.Remove(tmpPath) // no-op after a successful rename

	argv, stdinText, err := t.argv(voice, textPath, tmpPath, scratch)
	if err != nil {
		return "", 0, 0, err
	}
	// ttspath1227: same ~/.local/bin PATH guarantee shell_exec
	// (path1216) and code_exec (codeexec1218) already have. The
	// synthesizer was resolved on the daemon PATH and run with
	// scrubEnv() verbatim, so a user-installed synthesizer/ffmpeg
	// in ~/.local/bin was "not found" under a daemon PATH without
	// it. Resolve against the augmented env and pass that env to
	// the child (scrub first — cannot resurrect secrets).
	env := shellEnv1216(scrubEnv())
	bin, err := lookPathInEnv1227(argv[0], env)
	if err != nil {
		if t.backend() == "indic" && len(t.deps.Command) == 0 {
			return "", 0, 0, fmt.Errorf("Indic TTS python runtime %q not found: create the venv (python3 -m venv ~/.orion/tts-venv && ~/.orion/tts-venv/bin/pip install onnxruntime numpy) or set text_to_speech.python", argv[0])
		}
		return "", 0, 0, fmt.Errorf("speech synthesizer %q not found in PATH: install it (the flite backend needs ffmpeg built with libflite) or set text_to_speech.command to an installed synthesizer", argv[0])
	}
	timeout := ttsTimeout
	if t.backend() == "indic" && len(t.deps.Command) == 0 {
		timeout = indicTTSTimeout
	}
	runCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	cmd := exec.CommandContext(runCtx, bin, argv[1:]...)
	cmd.Dir = scratch
	// Scrubbed environment (M-C9b review minor): env-supplied
	// secrets must not reach the synthesizer, matching
	// shell_exec/hooks/MCP. env is that scrub plus the
	// ttspath1227 ~/.local/bin PATH guarantee above.
	cmd.Env = env
	if stdinText {
		cmd.Stdin = strings.NewReader(text)
	}
	stderr := &cappedBuffer{cap: 4096}
	cmd.Stderr = stderr
	// Stdout is discarded: the audio contract is the output
	// file. A synthesizer chatting on stdout must not pollute
	// the tool result.
	cmd.Stdout = nil
	// Own process group + group kill on timeout (the hooks
	// pattern): a synthesizer that spawns children would
	// otherwise outlive the kill of the direct child and hold
	// the stderr pipe open, leaving cmd.Run blocked until the
	// grandchild exits. WaitDelay bounds the wait regardless.
	// Cancel only fires while the direct child is still
	// running, so a synthesizer that forks a grandchild and
	// exits first orphaned it — stderr-holding after
	// WaitDelay, stderr-detached on a clean return (r330b,
	// snaporphan r327 residual). The contract is a finished
	// WAV on exit; no descendant may legitimately survive,
	// so the group is killed unconditionally after Run.
	launchargs.Group(cmd)
	cmd.Cancel = func() error {
		if cmd.Process == nil {
			return nil
		}
		return launchargs.Signal(-cmd.Process.Pid, syscall.SIGKILL)
	}
	cmd.WaitDelay = 2 * time.Second
	runErr := cmd.Run()
	// r330b: kill the group unconditionally (ESRCH-safe no-op
	// when empty). Error semantics unchanged: ErrWaitDelay is
	// still returned for a pipe-holding grandchild, as r327 kept.
	if cmd.Process != nil {
		_ = launchargs.Signal(-cmd.Process.Pid, syscall.SIGKILL)
	}
	if err := runErr; err != nil {
		if runCtx.Err() == context.DeadlineExceeded && ctx.Err() == nil {
			return "", 0, 0, fmt.Errorf("speech synthesizer %q timed out after %s; nothing saved", argv[0], timeout)
		}
		// Stderr is withheld verbatim (M-J2 fix round 1,
		// P2-6): a synthesizer can echo the plain input text
		// itself, and key-shaped redaction cannot know that
		// text is private. This error reaches the model, the
		// chat and the log, so only the exit status and the
		// stderr byte count travel — never its content.
		if n := len(strings.TrimSpace(stderr.String())); n > 0 {
			return "", 0, 0, fmt.Errorf("speech synthesizer %q failed: %v (stderr withheld, %d bytes: it can echo the spoken text)", argv[0], err, n)
		}
		return "", 0, 0, fmt.Errorf("speech synthesizer %q failed: %v", argv[0], err)
	}

	info, err := os.Stat(tmpPath)
	if err != nil {
		return "", 0, 0, fmt.Errorf("speech synthesizer %q produced no output file", argv[0])
	}
	if info.Size() == 0 || info.Size() > maxTTSOutputBytes {
		return "", 0, 0, fmt.Errorf("speech synthesizer %q produced %d bytes (cap %d); nothing saved", argv[0], info.Size(), maxTTSOutputBytes)
	}
	head := make([]byte, 4096)
	// Non-blocking regular-only open (statecap19 r267): the
	// Stat cap check above does not bind the opened object —
	// a FIFO swapped in after it blocked os.Open forever.
	f, err := openRegularFile(tmpPath)
	if err != nil {
		return "", 0, 0, fmt.Errorf("read synthesized audio: %w", err)
	}
	n, _ := f.Read(head)
	f.Close()
	duration, sampleRate, channels, ok := wavInfo(head[:n], info.Size())
	if !ok {
		return "", 0, 0, fmt.Errorf("speech synthesizer %q did not produce a WAV file; nothing saved (the command must write WAV audio to {output})", argv[0])
	}
	if t.backend() == "indic" && len(t.deps.Command) == 0 && sampleRate != 0 &&
		(sampleRate != indicSampleRate || channels != 1) {
		return "", 0, 0, fmt.Errorf("Indic TTS produced %d Hz %d-channel WAV, want %d Hz mono; nothing saved (wrong model or runtime?)", sampleRate, channels, indicSampleRate)
	}
	// Loudness-normalise before delivery (owner live-playback
	// finding 2026-12-11: Indic output barely audible at 77%
	// sink volume; loudnorm I=-14 made it clearly audible).
	// Best-effort: a normalisation failure must not lose the
	// synthesis, so errors leave the original WAV in place.
	_ = normalizeWAVLoudness(tmpPath)
	// statecap28 r277: NOFOLLOW regular-only fd chmod — path
	// Chmod followed a symlink swapped onto the synth output.
	if err := chmodRegularNoFollow(tmpPath, 0o600); err != nil {
		return "", 0, 0, fmt.Errorf("save speech audio: %w", err)
	}
	if err := os.Rename(tmpPath, finalPath); err != nil {
		return "", 0, 0, fmt.Errorf("save speech audio to %s: %w", finalPath, err)
	}
	return finalPath, info.Size(), duration, nil
}

// backend resolves the configured backend name; empty means
// the Indic default (config normally resolves this already).
func (t *textToSpeechTool) backend() string {
	if b := strings.ToLower(strings.TrimSpace(t.deps.Backend)); b != "" {
		return b
	}
	if len(t.deps.Command) > 0 {
		return "local"
	}
	return "indic"
}

// indicRunner is the embedded Python driver for the Indic
// backend: argv is [model_dir, output, voice] and the text
// arrives on stdin — never argv. It loads TinyTTSOnnx from the
// model dir (the package ships inside it) and writes 24 kHz
// mono WAV via the runtime's own save_wav.
const indicRunner = `import sys

model_dir, output, voice = sys.argv[1], sys.argv[2], sys.argv[3]
text = sys.stdin.read()
if not text.strip():
    sys.exit("empty text")
sys.path.insert(0, model_dir)
from indic_tiny_tts import TinyTTSOnnx

tts = TinyTTSOnnx.from_pretrained(model_dir)
wav = tts.synthesize(text, voice=voice)
if len(wav) == 0:
    sys.exit("synthesis produced no audio")
tts.save_wav(wav, output)
`

// checkIndicModel verifies the model dir shape before exec so
// a missing model is a clear unavailable error, not a Python
// traceback. Existence is checked here, at call time — never
// at config load, so a missing model cannot stop the daemon.
func (t *textToSpeechTool) checkIndicModel() error {
	model := strings.TrimSpace(t.deps.ModelDir)
	if model == "" {
		return fmt.Errorf("Indic TTS model dir is not configured: set text_to_speech.model_dir to the indic-tiny-tts-bengali model directory")
	}
	for _, rel := range []string{
		"config.json",
		filepath.Join("onnx", "text_encoder.onnx"),
		filepath.Join("onnx", "flow_decoder.onnx"),
		filepath.Join("onnx", "vocoder.onnx"),
		"indic_tiny_tts",
	} {
		if _, err := os.Stat(filepath.Join(model, rel)); err != nil {
			return fmt.Errorf("Indic TTS model not found at %s (missing %s): download indic-tiny-tts-bengali there or set text_to_speech.model_dir", model, rel)
		}
	}
	return nil
}

// argv builds the synthesizer argv. A configured command gets
// {textfile} (absolute), {output} and {voice} substituted into
// its elements, and the text on stdin for synthesizers that
// read it there (piper). The indic backend execs the Python
// runtime with the embedded runner (written into the scratch
// dir) and the text on stdin. The flite/local default is the
// ffmpeg flite invocation: the textfile is the relative
// text.txt (cwd is the scratch dir) so no path enters the
// filter string, and stdin is not fed (-nostdin). The user
// text itself is never an argv element in any backend.
func (t *textToSpeechTool) argv(voice, textPath, outputPath, scratch string) (argv []string, stdinText bool, err error) {
	if len(t.deps.Command) > 0 {
		replacer := strings.NewReplacer(
			"{textfile}", textPath,
			"{output}", outputPath,
			"{voice}", voice,
		)
		argv = make([]string, len(t.deps.Command))
		for i, elem := range t.deps.Command {
			argv[i] = replacer.Replace(elem)
		}
		return argv, true, nil
	}
	if t.backend() == "indic" {
		if err := t.checkIndicModel(); err != nil {
			return nil, false, err
		}
		python := strings.TrimSpace(t.deps.Python)
		if python == "" {
			return nil, false, fmt.Errorf("Indic TTS python runtime is not configured: set text_to_speech.python to a Python with onnxruntime+numpy (e.g. ~/.orion/tts-venv/bin/python)")
		}
		runner := filepath.Join(scratch, "indic_runner.py")
		if err := os.WriteFile(runner, []byte(indicRunner), 0o600); err != nil {
			return nil, false, fmt.Errorf("write Indic TTS runner: %w", err)
		}
		return []string{python, runner, strings.TrimSpace(t.deps.ModelDir), outputPath, voice}, true, nil
	}
	return []string{
		"ffmpeg", "-hide_banner", "-loglevel", "error", "-nostdin",
		"-f", "lavfi",
		"-i", "flite=textfile=text.txt:voice=" + voice,
		"-y", outputPath,
	}, false, nil
}

// wavInfo validates the RIFF/WAVE magic and, when the fmt and
// data chunk headers are in the head bytes, computes the
// duration from the data chunk size and byte rate and reports
// the sample rate and channel count. ok is false when the
// bytes are not a WAV at all; duration/rate are 0 when it is a
// WAV whose headers sit beyond the head window.
func wavInfo(head []byte, fileSize int64) (duration time.Duration, sampleRate uint32, channels uint16, ok bool) {
	if len(head) < 44 || string(head[0:4]) != "RIFF" || string(head[8:12]) != "WAVE" {
		return 0, 0, 0, false
	}
	var byteRate uint32
	off := 12
	for off+8 <= len(head) {
		chunkID := string(head[off : off+4])
		chunkSize := binary.LittleEndian.Uint32(head[off+4 : off+8])
		switch chunkID {
		case "fmt ":
			if off+8+16 <= len(head) {
				channels = binary.LittleEndian.Uint16(head[off+8+2 : off+8+4])
				sampleRate = binary.LittleEndian.Uint32(head[off+8+4 : off+8+8])
				byteRate = binary.LittleEndian.Uint32(head[off+8+8 : off+8+12])
			}
		case "data":
			if byteRate > 0 {
				// The data chunk may claim more than the
				// file holds (streaming writers); trust
				// the smaller of claim and reality.
				dataBytes := int64(chunkSize)
				if avail := fileSize - int64(off+8); avail >= 0 && avail < dataBytes {
					dataBytes = avail
				}
				return time.Duration(float64(dataBytes) / float64(byteRate) * float64(time.Second)), sampleRate, channels, true
			}
			return 0, sampleRate, channels, true
		}
		// Chunks are word-aligned.
		off += 8 + int(chunkSize) + int(chunkSize%2)
	}
	return 0, sampleRate, channels, true
}

// Loudness targets for normalizeWAVLoudness: RMS -16 dBFS
// (near the loudnorm I=-14 the owner confirmed clearly
// audible; speech RMS sits a little under integrated
// loudness), peak ceiling -1 dBFS, gain capped at +30 dB so
// near-silence is never amplified into noise.
const (
	ttsTargetRMS   = 0.158 // -16 dBFS
	ttsPeakCeiling = 0.89  // -1 dBFS
	ttsMaxGain     = 32.0  // +30 dB
)

// normalizeWAVLoudness gains a PCM16 WAV file in place toward
// the target RMS so voice replies are clearly audible without
// maxing system volume. Gain only ever goes up: an already
// loud file is left byte-identical, silence is left alone,
// and peaks are soft-clipped (tanh) at the ceiling instead of
// hard-clipping above 0 dBFS. Non-PCM16 WAVs are skipped.
// The file size never changes.
func normalizeWAVLoudness(path string) error {
	// Bounded read (statecap19 r267): plain os.ReadFile
	// blocked on a FIFO and loaded unbounded bytes; the cap
	// is the existing synthesizer output cap. Refusal is the
	// existing best-effort error leg — original left in place.
	raw, err := readRegularFileBounded(path, maxTTSOutputBytes)
	if err != nil {
		return err
	}
	if len(raw) < 44 || string(raw[0:4]) != "RIFF" || string(raw[8:12]) != "WAVE" {
		return fmt.Errorf("not a WAV file")
	}
	var audioFormat, bitsPerSample uint16
	dataOff, dataLen := -1, 0
	off := 12
	for off+8 <= len(raw) {
		chunkID := string(raw[off : off+4])
		chunkSize := int(binary.LittleEndian.Uint32(raw[off+4 : off+8]))
		body := off + 8
		if body+chunkSize > len(raw) {
			chunkSize = len(raw) - body
		}
		switch chunkID {
		case "fmt ":
			if chunkSize >= 16 {
				audioFormat = binary.LittleEndian.Uint16(raw[body : body+2])
				bitsPerSample = binary.LittleEndian.Uint16(raw[body+14 : body+16])
			}
		case "data":
			dataOff, dataLen = body, chunkSize
		}
		off = body + chunkSize + chunkSize%2
	}
	if audioFormat != 1 || bitsPerSample != 16 || dataOff < 0 || dataLen < 2 {
		return nil // not PCM16: leave it exactly as synthesized
	}
	data := raw[dataOff : dataOff+dataLen]
	var sum float64
	count := 0
	for i := 0; i+2 <= len(data); i += 2 {
		v := float64(int16(binary.LittleEndian.Uint16(data[i:i+2]))) / 32768
		sum += v * v
		count++
	}
	if count == 0 {
		return nil
	}
	rms := math.Sqrt(sum / float64(count))
	if rms < 1e-4 || rms >= ttsTargetRMS {
		return nil // silence or already loud enough
	}
	gain := ttsTargetRMS / rms
	if gain > ttsMaxGain {
		gain = ttsMaxGain
	}
	for i := 0; i+2 <= len(data); i += 2 {
		v := float64(int16(binary.LittleEndian.Uint16(data[i:i+2]))) / 32768
		y := ttsPeakCeiling * math.Tanh(gain*v/ttsPeakCeiling)
		s := int16(math.Round(y * 32767))
		binary.LittleEndian.PutUint16(data[i:i+2], uint16(s))
	}
	return os.WriteFile(path, raw, 0o600)
}
