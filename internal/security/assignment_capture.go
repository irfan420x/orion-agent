package security

import (
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

// Statically-known assignment capture (review fix round 4, M-F3
// P2): a value that reaches a variable through a for-loop list,
// `set --` / `shift` / function-call positional parameters, a
// conditional (`&&`/`||`) or subshell reassignment, or a
// heredoc/herestring `read` used to be invisible to the variable
// tracker, so `for x in $HOME; do cat $x/.orion/config.json; done`,
// `set -- $HOME; cat $1/.orion/config.json`,
// `x=$HOME; false && x=/tmp; cat $x/.orion/config.json` and
// `read x <<EOF` with a $HOME body all waved through even though
// every value is statically known. The capture layer below records
// those values into the same vars map the parameter-expansion
// engine resolves, so read/write/cd/ln/command-position checks see
// them like a plain assignment.
//
// A variable that can hold several possible values at the point of
// use (a loop list, a conditional reassignment that may not have
// run, several function calls with different arguments) is stored
// as a union: a sentinel first element followed by the alternative
// raw values. The expansion engine returns every alternative as a
// branch, exactly like the both-branches rule for operator forms.
// An alternative that cannot be resolved statically (a value read
// from a file, an unassigned variable in a list) is the unknown
// alternative: it expands as an unknown branch, so read checks run
// on the known branches and the unknown one stays in the documented
// unresolvable-variable class, while write targets refuse it.
// Overflowing the alternative bound is fail-closed, like the glob,
// brace, cwd-union and parameter-variant bounds.
//
// Scopes: an assignment inside a subshell, an if/for/while/case
// body, a function body or a conditional brace group is definite
// while that scope is being checked and is unioned with the
// pre-scope value when the scope ends, because after the scope the
// shell may or may not have run it (or, for a subshell, definitely
// did not keep it). That keeps `for d in a b; do mkdir -p $d; done`
// and `(x=/tmp; echo hi > $x/out)` precise inside the scope while
// `x=$HOME; (x=/tmp); cat $x/.orion/config.json` is still refused
// after it.

const unionSentinel = "\x00orion-union\x00"
const unknownAlt = "$(__orion_unknown__)"
const overflowAlt = "\x00orion-overflow\x00"
const maxUnionAlts = 64
const maxCaptureLines = 512

// maxSubstDepth bounds command/process substitution (and eval
// producer) nesting in the capture layer (round 11 P2): nested
// producer substitution re-derived every deeper level at every
// ancestor, so a depth-100 nest (~1 KiB, well inside the 64 KiB
// cap) hung the checker for minutes. Past this generous bound
// (realistic commands nest a handful of substitutions) the
// producer output is the overflow alternative and the command
// is refused fail-closed, like the other capture bounds.
const maxSubstDepth = 16

// isUnionValue reports whether a stored variable value is a union
// of alternatives (see above) rather than a plain token list.
func isUnionValue(tokens []string) bool {
	return len(tokens) > 0 && tokens[0] == unionSentinel
}

// altsOfTokens returns the alternative raw values of a stored
// variable value: the union alternatives, or the single joined
// value of a plain assignment.
func altsOfTokens(tokens []string) []string {
	if isUnionValue(tokens) {
		return append([]string(nil), tokens[1:]...)
	}
	return []string{strings.Join(tokens, " ")}
}

// rawAlternatives returns the alternatives recorded for name and
// whether name is recorded at all.
func rawAlternatives(vars map[string][]string, name string) ([]string, bool) {
	tokens, ok := vars[name]
	if !ok {
		return nil, false
	}
	return altsOfTokens(tokens), true
}

func dedupeAlts(alts []string) []string {
	seen := map[string]bool{}
	out := alts[:0]
	for _, alt := range alts {
		if !seen[alt] {
			seen[alt] = true
			out = append(out, alt)
		}
	}
	return out
}

// setVarAlts records alts as the possible values of name. A single
// ordinary alternative is stored as a plain token list, so command
// position splicing (`x=rm; $x -rf /`) keeps working unchanged.
func setVarAlts(vars map[string][]string, name string, alts []string) {
	alts = dedupeAlts(append([]string(nil), alts...))
	if len(alts) == 0 {
		alts = []string{""}
	}
	if len(alts) > maxUnionAlts {
		alts = append(alts[:maxUnionAlts], overflowAlt)
	}
	if len(alts) == 1 && alts[0] != unknownAlt && alts[0] != overflowAlt {
		// A value tokenize would not reproduce exactly (a
		// literal tab/newline from an explicit IFS or a
		// quoted value, round 8 P2) is stored in union form
		// so the exact characters survive to the splitter;
		// command-position splicing tokenizes the
		// alternative at the use site instead.
		if toks := tokenize(alts[0]); strings.Join(toks, " ") == alts[0] {
			vars[name] = toks
			return
		}
	}
	vars[name] = append([]string{unionSentinel}, alts...)
}

// unionVarAlts records alts unioned with the previously possible
// values of name (the unknown alternative when name was not
// recorded: a conditional assignment may not have run, leaving the
// variable at its unresolvable previous value).
func unionVarAlts(vars map[string][]string, name string, alts []string) {
	prev, ok := rawAlternatives(vars, name)
	if !ok {
		prev = []string{unknownAlt}
	}
	setVarAlts(vars, name, append(prev, alts...))
}

// captureAlts expands one captured word (a for-list item, a
// positional argument) into its possible values: every expansion
// branch, word-split the way the shell splits an unquoted list
// item (`y="$HOME /tmp"; for x in $y; ...` iterates both words).
// Glob and brace text is preserved for the operand checks to
// expand; an unresolvable branch becomes the unknown alternative
// and a malformed/over-bound expansion of a known variable the
// overflow alternative (fail-closed).
func captureAlts(tok string, vars map[string][]string, ctx *checkCtx) []string {
	return captureAltsMode(tok, vars, ctx, true)
}

// captureAltsUnsplit is captureAlts for a word whose value does
// not word-split: an assignment right-hand side, where a
// command substitution's whole output is the value
// (`IFS=$(printf %s "$t")` with a tab in t assigns the tab;
// splitting the captured output on the current IFS dropped it
// to empty, round 9).
func captureAltsUnsplit(tok string, vars map[string][]string, ctx *checkCtx) []string {
	return captureAltsMode(tok, vars, ctx, false)
}

func captureAltsMode(tok string, vars map[string][]string, ctx *checkCtx, split bool) []string {
	if tok == "" {
		return []string{""}
	}
	if ctx == nil {
		ctx = newCheckCtx()
	}
	if strings.Contains(tok, "$(") || strings.Contains(tok, "`") || strings.Contains(tok, "$[") {
		return cmdSubstAlts(tok, vars, ctx, split)
	}
	var alts []string
	for _, cwd := range ctx.cwds {
		for _, pwd := range ctx.pwdValues(vars, cwd) {
			for _, oldpwd := range ctx.oldPwdValuesFor(vars) {
				var res paramResult
				if split {
					res = expandParamVariantsFields(tok, vars, pwd, oldpwd)
				} else {
					res = expandParamVariants(tok, vars, pwd, oldpwd)
				}
				if res.failClosed {
					alts = append(alts, overflowAlt)
				}
				if res.unknown() {
					alts = append(alts, unknownAlt)
				}
				for _, v := range res.variants {
					alts = append(alts, v.text)
				}
			}
		}
	}
	if codeRawShape(tok) {
		// Assignment-shaped word with a quoted right-hand
		// side: the quotes may be data (eval code captured
		// through printf -v/read/set/function arguments,
		// round 11 P2), not only assignment syntax. The
		// raw reading is a further alternative; outcomes
		// union, as in assignmentValueAlts.
		alts = append(alts, tok)
	}
	if strings.Contains(tok, "\"") {
		// Eval code copied through another variable
		// (`e="$c"` where c holds `x="/tmp $HOME"`, round
		// 16 P2): expanding the reference strips the
		// quotes that are data in the code, so the
		// quote-as-data reading of the recorded value is
		// a further alternative. A slash-joined value
		// copied the same way keeps its split protection
		// (see joinedArrayAlts).
		alts = append(alts, codeCopyAlts(tok, vars, ctx)...)
		alts = append(alts, markedCopyAlts(tok, vars, ctx)...)
	}
	if len(alts) == 0 {
		alts = []string{unknownAlt}
	}
	return dedupeAlts(alts)
}

// cmdSubstAlts captures a word containing a command substitution
// whose output is statically known (`x=$(echo $HOME)`,
// `for x in $(printf %s $HOME); ...`): the producer line is
// substituted into the word and captured. A substitution with no
// static producer is the unknown alternative; an arithmetic
// substitution is a number.
func cmdSubstAlts(tok string, vars map[string][]string, ctx *checkCtx, split bool) []string {
	// Arithmetic: $((expr)) or $[expr] is always numeric.
	if i := strings.Index(tok, "$(("); i >= 0 {
		end := strings.Index(tok[i:], "))")
		if end < 0 {
			return []string{"0"}
		}
		if hasArithSideEffectPattern(tok) {
			vars = snapshotVars(vars)
			recordArithSideEffects(tok[i+3:i+end], vars, true)
		}
		return captureAltsMode(tok[:i]+"0"+tok[i+end+2:], vars, ctx, split)
	}
	if i := strings.Index(tok, "$["); i >= 0 {
		end := strings.IndexByte(tok[i:], ']')
		if end < 0 {
			return []string{"0"}
		}
		if hasArithSideEffectPattern(tok) {
			vars = snapshotVars(vars)
			recordArithSideEffects(tok[i+2:i+end], vars, true)
		}
		return captureAltsMode(tok[:i]+"0"+tok[i+end+1:], vars, ctx, split)
	}
	var inner, prefix, suffix string
	backtickInner := false
	if i := strings.Index(tok, "$("); i >= 0 {
		width := scanParenGroup(tok[i:])
		if i+width > len(tok) {
			return []string{unknownAlt}
		}
		inner = tok[i+2 : i+width-1]
		prefix, suffix = tok[:i], tok[i+width:]
	} else if i := strings.IndexByte(tok, '`'); i >= 0 {
		end := strings.IndexByte(tok[i+1:], '`')
		if end < 0 {
			return []string{unknownAlt}
		}
		inner = tok[i+1 : i+1+end]
		prefix, suffix = tok[:i], tok[i+1+end+1:]
		backtickInner = true
	} else {
		return []string{unknownAlt}
	}
	if ctx.substDepth >= maxSubstDepth {
		return []string{overflowAlt}
	}
	ctx.substDepth++
	defer func() { ctx.substDepth-- }()
	outputs := producerOutputsForSegments(
		splitSegmentInfos(tokenize(inner)), vars, ctx, 0)
	if backtickInner {
		// The merged backtick token lost which backslashes
		// were single-quoted data (`printf '/tmp\t%s'`):
		// re-tokenizing the inner text reads \t as an
		// escaped t. The backslash-protected reading is a
		// second alternative and outcomes union (round 10
		// P2, backtick printf producer).
		if protected := protectBackslashes(inner); protected != inner {
			outputs = append(outputs, producerOutputsForSegments(
				splitSegmentInfos(tokenize(protected)), vars, ctx, 0)...)
		}
	}
	if len(outputs) == 0 {
		return []string{unknownAlt}
	}
	var alts []string
	for _, out := range outputs {
		// Command substitution strips trailing newlines
		// from the producer output, exactly: leading and
		// internal whitespace (space included) survives.
		text := strings.TrimRight(out.text, "\n")
		alts = append(alts, captureAltsMode(prefix+text+suffix, vars, ctx, split)...)
		joined := prefix + text + suffix
		// A retained quote at either end (the closing
		// quote of a quoted first component, as in
		// `c="`echo 'x='`"'"/tmp $HOME"'`) does not
		// change the assignment shape of the code.
		shape := strings.TrimSuffix(strings.TrimPrefix(joined, "\""), "\"")
		if codeRawShape(joined) || codeRawShape(shape) {
			// Assignment-shaped producer text may be eval
			// code whose quotes are data (`echo
			// 'x="/tmp $HOME"'` in backticks, or a glued
			// concatenation that only becomes
			// assignment-shaped once joined:
			// `c=$(echo 'x=')` + "`echo '\"/tmp $HOME\"'`" + `, round 12 P2):
			// the quote-as-data reading is a further
			// alternative, as in expandOutputText
			// (round 11 P2, backtick-built code).
			// Quotes in the glued prefix/suffix
			// components may be data too: the
			// tokenizer cannot tell a single-quoted
			// component ('"/tmp $HOME"') from a
			// double-quoted one, so when the joined
			// word is assignment-shaped eval code
			// both readings union (`c=`echo 'x='` +
			// `'"/tmp $HOME"'`, round 13 P2).
			alts = append(alts, captureAltsMode(
				escapeQuotesOutsideProducers(prefix)+
					escapeQuotesAsData(text)+
					escapeQuotesOutsideProducers(suffix), vars, ctx, split)...)
		}
		// A whole-array join or copied eval code in the
		// producer output (b=`echo "${a[*]}"`, round 16
		// P2): the joined / quote-as-data readings are
		// further exact alternatives, markers kept.
		for _, cand := range joinedWordAlts(joined, vars, ctx) {
			alts = append(alts, escapeLiteralAlt(stripOuterQuotes(cand)))
		}
		for _, code := range codeCopyAlts(joined, vars, ctx) {
			alts = append(alts, escapeLiteralAlt(code))
		}
		for _, marked := range markedCopyAlts(joined, vars, ctx) {
			alts = append(alts, escapeLiteralAlt(marked))
		}
	}
	return dedupeAlts(alts)
}

// protectBackslashes doubles backslashes outside quotes so
// re-tokenizing keeps them as literal backslash characters.
func protectBackslashes(s string) string {
	var b strings.Builder
	var quote byte
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case quote != 0:
			b.WriteByte(c)
			if c == quote {
				quote = 0
			}
		case c == '\'' || c == '"':
			quote = c
			b.WriteByte(c)
		case c == '\\':
			b.WriteString(`\\`)
		default:
			b.WriteByte(c)
		}
	}
	return b.String()
}

// substProducerOutputs returns the static producer output
// alternatives inside the command/process substitution that
// starts after segment idx (`x=$(echo $HOME)`,
// `read x < <(echo $HOME)` — the tokenizer splits the
// substitution into its own segments).
func substProducerOutputs(segs []segmentInfo, idx int, vars map[string][]string, ctx *checkCtx, depth int) (outputs []producerOutput, arithmetic bool) {
	if idx < 0 || idx >= len(segs) || len(segs[idx].sepsAfter) == 0 ||
		segs[idx].sepsAfter[0] != "(" {
		return nil, false
	}
	if len(segs[idx].sepsAfter) > 1 && segs[idx].sepsAfter[1] == "(" {
		return nil, true
	}
	parenDepth := 0
	var inner []segmentInfo
	for j := idx + 1; j < len(segs); j++ {
		for _, sep := range segs[j].sepsBefore {
			switch sep {
			case "(":
				parenDepth++
			case ")":
				parenDepth--
			}
		}
		if parenDepth <= 0 {
			break
		}
		inner = append(inner, segs[j])
	}
	if depth >= maxSubstDepth {
		return []producerOutput{{text: overflowAlt}}, false
	}
	return producerOutputsForSegments(inner, vars, ctx, depth+1), false
}

// escapeLiteralAlt escapes a literal captured value (a quoted-
// heredoc body field) so expanding it later yields the literal
// text, not a further expansion: `read x <<'EOF'` with a $HOME body
// sets x to the characters $HOME, not to the home directory.
func escapeLiteralAlt(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] == '$' || s[i] == '`' || s[i] == '\\' ||
			s[i] == '"' || s[i] == '\'' {
			b.WriteByte('\\')
		}
		b.WriteByte(s[i])
	}
	return b.String()
}

// splitReadFields splits one input line into exactly n read
// values the way `read` does (review fix round 7): fields split
// on IFS with the same empty-field rules as word splitting
// (leading/doubled non-whitespace delimiters make empty fields,
// IFS whitespace collapses and is ignored at the edges), and
// the last name takes the remainder verbatim — delimiters
// included — minus trailing IFS whitespace. Missing fields are
// empty. An empty IFS assigns the whole line to the first name.
func splitReadFields(text, ifs string, ifsSet bool, n int) []string {
	out := make([]string, n)
	if n == 0 {
		return out
	}
	if !ifsSet {
		ifs = " \t\n"
	}
	if ifs == "" {
		out[0] = text
		return out
	}
	isIFS := func(c byte) bool { return strings.ContainsRune(ifs, rune(c)) }
	isWS := func(c byte) bool {
		return isIFS(c) && (c == ' ' || c == '\t' || c == '\n')
	}
	i := 0
	for i < len(text) && isWS(text[i]) {
		i++
	}
	trimTrailingWS := func(v string) string {
		for len(v) > 0 && isWS(v[len(v)-1]) {
			v = v[:len(v)-1]
		}
		return v
	}
	for k := 0; k < n-1; k++ {
		if i >= len(text) {
			return out
		}
		start := i
		for i < len(text) && !isIFS(text[i]) {
			i++
		}
		out[k] = text[start:i]
		if i >= len(text) {
			return out
		}
		// Consume one delimiter, as in splitMarkedFields.
		if isWS(text[i]) {
			for i < len(text) && isWS(text[i]) {
				i++
			}
			if i < len(text) && isIFS(text[i]) {
				i++
				for i < len(text) && isWS(text[i]) {
					i++
				}
			}
		} else {
			i++
			for i < len(text) && isWS(text[i]) {
				i++
			}
		}
	}
	if i < len(text) {
		out[n-1] = trimTrailingWS(text[i:])
	}
	return out
}

// captureLineVarAlts assigns captured input lines to read variable
// names the way `read` does: fields split on whitespace, the last
// name takes the remainder, missing fields are empty. Every line
// and every expansion branch contributes alternatives. A literal
// line (quoted heredoc delimiter) is not expanded.
func captureLineVarAlts(lines, names []string, vars map[string][]string, ctx *checkCtx, literal bool, ifsAlts []string) map[string][]string {
	out := map[string][]string{}
	if ctx == nil {
		ctx = newCheckCtx()
	}
	// Bound the analysis (review fix round 5 P3): identical
	// lines are analysed once, and past maxCaptureLines
	// distinct lines the capture fails closed (overflow)
	// instead of expanding every line of a huge heredoc.
	seenLine := map[string]bool{}
	var distinct []string
	for _, line := range lines {
		if !seenLine[line] {
			seenLine[line] = true
			distinct = append(distinct, line)
		}
	}
	lines = distinct
	if len(lines) > maxCaptureLines {
		for _, name := range names {
			out[name] = []string{overflowAlt}
		}
		return out
	}
	assignFields := func(text string) {
		// Split per IFS alternative (round 9): several
		// possible IFS values are alternatives, not one
		// unioned delimiter set.
		for _, ifs := range ifsAlts {
			fields := splitReadFields(text, ifs, true, len(names))
			for i, name := range names {
				value := fields[i]
				if literal {
					value = escapeLiteralAlt(value)
				}
				out[name] = append(out[name], value)
			}
		}
	}
	for _, line := range lines {
		if literal {
			assignFields(line)
			continue
		}
		if codeRawShape(line) {
			// Read-captured eval code: the quoted
			// whitespace is data in the code, so the
			// raw line is a further alternative beside
			// its expansion (round 11 P2).
			assignFields(line)
		}
		// A whole-array join in the input line (`read b
		// <<< "${a[*]}"`, `read x y`, `mapfile`, a
		// while-read herestring, round 16 P2) and eval
		// code copied into the line (`read e <<< "$c"`):
		// expanding the line generically unions the
		// elements / strips the data quotes, so the
		// joined and quote-as-data readings assign as
		// further alternatives, split by read's own
		// field rules.
		for _, joined := range joinedWordAlts(line, vars, ctx) {
			assignFields(stripOuterQuotes(joined))
			if strings.Contains(joined, quoteMarkStart) {
				assignFields(stripQuoteMarkers(stripOuterQuotes(joined)))
			}
		}
		for _, code := range codeCopyAlts(line, vars, ctx) {
			assignFields(code)
		}
		for _, marked := range markedCopyAlts(line, vars, ctx) {
			assignFields(marked)
		}
		seenVariant := map[string]bool{}
		for _, cwd := range ctx.cwds {
			for _, pwd := range ctx.pwdValues(vars, cwd) {
				for _, oldpwd := range ctx.oldPwdValuesFor(vars) {
					res := expandParamVariants(line, vars, pwd, oldpwd)
					if res.failClosed {
						for _, name := range names {
							out[name] = append(out[name], overflowAlt)
						}
					}
					if res.unknown() {
						for _, name := range names {
							out[name] = append(out[name], unknownAlt)
						}
					}
					for _, v := range res.variants {
						if seenVariant[v.text] {
							continue
						}
						seenVariant[v.text] = true
						assignFields(v.text)
					}
				}
			}
		}
	}
	for name := range out {
		out[name] = dedupeAlts(out[name])
	}
	return out
}

// segmentInfo is one command segment with the separators around
// it. The capture layer needs the separators: `&&`/`||` make an
// assignment conditional, `|`/`&` put it in a subshell, and
// parentheses/braces delimit scopes. Consecutive `&`/`|` tokens
// are combined into the `&&`/`||` operators.
type segmentInfo struct {
	toks       []string
	sepsBefore []string
	sepsAfter  []string
}

func splitSegmentInfos(tokens []string) []segmentInfo {
	var segs []segmentInfo
	var cur []string
	var seps []string
	flush := func() {
		if len(cur) > 0 {
			segs = append(segs, segmentInfo{toks: cur, sepsBefore: seps})
			cur = nil
			seps = nil
		}
	}
	for i := 0; i < len(tokens); i++ {
		t := tokens[i]
		switch t {
		case ";", "\n", "\r", "(", ")", "{", "}":
			flush()
			seps = append(seps, t)
		case "&", "|":
			flush()
			if i+1 < len(tokens) && tokens[i+1] == t {
				seps = append(seps, t+t)
				i++
			} else {
				seps = append(seps, t)
			}
		default:
			cur = append(cur, t)
		}
	}
	flush()
	for i := range segs {
		if i+1 < len(segs) {
			segs[i].sepsAfter = segs[i+1].sepsBefore
		} else {
			segs[i].sepsAfter = seps
		}
	}
	return segs
}

func hasSep(seps []string, want string) bool {
	for _, s := range seps {
		if s == want {
			return true
		}
	}
	return false
}

// heredoc is one statically-parsed heredoc: its delimiter, body
// lines, and whether the delimiter was quoted (body literal).
type heredoc struct {
	delim   string
	lines   []string
	literal bool
	strip   bool // <<- strips leading tabs
	// bodyStart/bodyEnd are the inclusive line indices of the
	// body in the command text, -1 when the body is empty. The
	// fork-bomb leg drops literal body lines (data, not code).
	bodyStart int
	bodyEnd   int
}

// parseHeredocs extracts heredoc bodies from the raw command text.
// The tokenizer treats body lines as ordinary segments, so the
// body a `read` will consume has to be recovered from the text:
// operators in order on a line, bodies after the line in the same
// order, each ending at its delimiter line. Herestrings (<<<) are
// not heredocs. An operator inside quotes or a comment is not one
// either.
func parseHeredocs(cmd string) []heredoc {
	var docs []heredoc
	var pending []int // indices into docs awaiting a body
	for lineIdx, rawLine := range strings.Split(cmd, "\n") {
		line := strings.TrimSuffix(rawLine, "\r")
		if len(pending) > 0 {
			doc := &docs[pending[0]]
			body := line
			if doc.strip {
				body = strings.TrimLeft(body, "\t")
			}
			if strings.TrimSpace(body) == doc.delim && (doc.strip || body == doc.delim || strings.TrimRight(body, " \t") == doc.delim) {
				pending = pending[1:]
				continue
			}
			if doc.bodyStart < 0 {
				doc.bodyStart = lineIdx
			}
			doc.bodyEnd = lineIdx
			doc.lines = append(doc.lines, body)
			continue
		}
		// Scan the line for heredoc operators outside quotes.
		var quote byte
		for i := 0; i < len(line); i++ {
			c := line[i]
			if quote != 0 {
				if c == '\\' && quote == '"' {
					i++
				} else if c == quote {
					quote = 0
				}
				continue
			}
			switch {
			case c == '\\':
				i++
			case c == '\'' || c == '"':
				quote = c
			case c == '#' && (i == 0 || line[i-1] == ' ' || line[i-1] == '\t' || line[i-1] == ';'):
				i = len(line) // comment: no operator after it
			case c == '<' && i+1 < len(line) && line[i+1] == '<':
				j := i + 2
				if j < len(line) && line[j] == '<' {
					i = j // herestring: skip the operator
					continue
				}
				doc := heredoc{bodyStart: -1, bodyEnd: -1}
				if j < len(line) && line[j] == '-' {
					doc.strip = true
					j++
				}
				for j < len(line) && (line[j] == ' ' || line[j] == '\t') {
					j++
				}
				delim, end, literal, ok := heredocDelimAt(line, j)
				if !ok {
					i = end // not a delimiter word (arithmetic shift etc.)
					continue
				}
				doc.literal = literal
				doc.delim = delim
				docs = append(docs, doc)
				pending = append(pending, len(docs)-1)
				i = end - 1
			}
		}
	}
	return docs
}

// readAssoc associates a read segment with the heredoc lines it
// will consume: the first line for a direct `read x <<EOF`, every
// line for a `while read x; do ...; done <<EOF` loop (each line is
// an iteration, and the body segments are checked before the done
// segment that carries the redirection).
type readAssoc struct {
	lines    []string
	literal  bool
	allLines bool
	// producerIdx, when > 0, is the done/brace segment carrying
	// a process-substitution producer (`done < <(echo $HOME)`,
	// review fix round 5 P3); its lines are computed at capture
	// time, when vars/ctx are known.
	producerIdx int
}

// segmentCommandToks strips leading shell keywords and assignment
// prefixes from a segment, returning the command tokens. It is the
// capture layer's view of where the command starts.
func segmentCommandToks(toks []string) []string {
	for len(toks) > 0 {
		switch toks[0] {
		case "then", "else", "do", "elif", "if", "while", "until", "!", "coproc":
			toks = toks[1:]
			continue
		}
		break
	}
	return skipAssignments(toks)
}

// heredocDelimsIn returns the heredoc delimiters named in a
// segment (<<EOF, <<-EOF, bare << EOF, glued read x<<EOF).
func heredocDelimsIn(toks []string) []string {
	var delims []string
	for i, tok := range toks {
		if tok == "<<" || tok == "<<-" {
			if i+1 < len(toks) {
				delims = append(delims, toks[i+1])
			}
			continue
		}
		if j := strings.Index(tok, "<<"); j >= 0 {
			rest := tok[j+2:]
			if strings.HasPrefix(rest, "<") {
				continue // herestring
			}
			rest = strings.TrimPrefix(rest, "-")
			if rest != "" {
				delims = append(delims, rest)
			}
		}
	}
	return delims
}

// herestringWordIn returns the word of a <<< redirection in a
// segment, if any.
func herestringWordIn(toks []string) (string, bool) {
	for i, tok := range toks {
		if tok == "<<<" {
			if i+1 < len(toks) {
				return toks[i+1], true
			}
			return "", true
		}
		if strings.HasPrefix(tok, "<<<") && len(tok) > 3 {
			return tok[3:], true
		}
	}
	return "", false
}

// scanReadAssociations matches parsed heredocs (and done-segment
// herestrings) to the read segments that consume them.
func scanReadAssociations(segs []segmentInfo, docs []heredoc) map[int]readAssoc {
	assoc := map[int]readAssoc{}
	isRead := make([]bool, len(segs))
	readDelim := make([]string, len(segs))
	for i, seg := range segs {
		cmd := segmentCommandToks(seg.toks)
		if len(cmd) > 0 && (filepath.Base(cmd[0]) == "read" ||
			filepath.Base(cmd[0]) == "mapfile" || filepath.Base(cmd[0]) == "readarray") {
			isRead[i] = true
			if delims := heredocDelimsIn(seg.toks); len(delims) > 0 {
				readDelim[i] = delims[0]
			}
		}
	}
	// done / brace-group segments carrying a heredoc delimiter:
	// the loop or group reads from it.
	doneDelim := map[int]string{}
	for i, seg := range segs {
		delims := heredocDelimsIn(seg.toks)
		if len(delims) == 0 {
			continue
		}
		if seg.toks[0] == "done" || hasSep(seg.sepsBefore, "}") ||
			strings.HasPrefix(seg.toks[0], "<<") {
			doneDelim[i] = delims[0]
		}
	}
	used := map[int]bool{}
	for _, doc := range docs {
		matched := -1
		allLines := false
		for i := range segs {
			if isRead[i] && !used[i] && readDelim[i] == doc.delim {
				matched = i
				break
			}
		}
		if matched < 0 {
			for doneIdx, delim := range doneDelim {
				if delim != doc.delim {
					continue
				}
				for i := 0; i < doneIdx; i++ {
					if isRead[i] && !used[i] && readDelim[i] == "" {
						matched = i
						allLines = true
					}
				}
				if matched >= 0 {
					break
				}
			}
		}
		if matched >= 0 {
			used[matched] = true
			assoc[matched] = readAssoc{lines: doc.lines, literal: doc.literal, allLines: allLines}
		}
	}
	// `while read x; do ...; done <<<word`: the herestring is on
	// the done segment, after the body segments.
	for i, seg := range segs {
		if seg.toks[0] != "done" {
			continue
		}
		word, ok := herestringWordIn(seg.toks)
		if !ok {
			continue
		}
		for j := 0; j < i; j++ {
			if isRead[j] && !used[j] && readDelim[j] == "" {
				if _, has := herestringWordIn(segs[j].toks); !has {
					used[j] = true
					assoc[j] = readAssoc{lines: []string{word}}
				}
			}
		}
	}
	// `while read x; do ...; done < <(echo $HOME)` (and the
	// brace-group form): the process-substitution producer is
	// on the done/closing segment, after the body segments.
	for i, seg := range segs {
		if len(seg.sepsAfter) == 0 || seg.sepsAfter[0] != "(" ||
			!hasSep(seg.toks, "<") {
			continue
		}
		if seg.toks[0] != "done" && !hasSep(seg.sepsBefore, "}") &&
			seg.toks[0] != "<" {
			continue
		}
		for j := 0; j < i; j++ {
			if isRead[j] && !used[j] && readDelim[j] == "" {
				if _, has := herestringWordIn(segs[j].toks); !has {
					used[j] = true
					assoc[j] = readAssoc{allLines: true, producerIdx: i}
				}
			}
		}
	}
	return assoc
}

// functionDefName reports whether a segment is a function
// definition header (`name()`, `function name`, `function name()`)
// and returns the function name.
func functionDefName(seg segmentInfo) (string, bool) {
	isName := func(s string) bool {
		if s == "" || !isVarStart(s[0]) || shellKeywords[s] {
			return false
		}
		for i := 0; i < len(s); i++ {
			if !isVarNameChar(s[i]) {
				return false
			}
		}
		return true
	}
	// A definition can lead a compound-command body or
	// condition segment: `then f() {...}`, `do f() {...}`,
	// `else f() {...}`, `if f() {...}; then`, `while f() {...};
	// do` (review fix round 7 P2: these were not registered
	// for call-time re-check at all).
	toks := seg.toks
	for len(toks) > 0 {
		switch toks[0] {
		case "then", "else", "do", "elif", "if", "while", "until", "!":
			toks = toks[1:]
			continue
		case "time":
			// Bash: `time f() {...}` (also `time -p`,
			// `time ! f() {...}`) defines f (round 8 P3).
			toks = toks[1:]
			if len(toks) > 0 && toks[0] == "-p" {
				toks = toks[1:]
			}
			continue
		}
		break
	}
	parenHeader := len(seg.sepsAfter) >= 2 && seg.sepsAfter[0] == "(" && seg.sepsAfter[1] == ")"
	if len(toks) == 1 && isName(toks[0]) && parenHeader {
		return toks[0], true
	}
	if len(toks) == 2 && toks[0] == "function" && isName(toks[1]) {
		return toks[1], true
	}
	return "", false
}

// specialBuiltins are the POSIX special builtins: an assignment
// prefix before one persists in the shell after it runs
// (`x=/tmp; x=$HOME :; cat $x/...` reads $HOME in dash), unlike a
// prefix before a regular command, which only sets that command's
// environment. `command`/`builtin` in front of one defeats the
// persistence for the prefix itself (dash-verified), so the match
// is on the exact first command word.
var specialBuiltins = map[string]bool{
	":": true, ".": true, "break": true, "continue": true,
	"eval": true, "exec": true, "exit": true, "export": true,
	"readonly": true, "return": true, "set": true, "shift": true,
	"times": true, "trap": true, "unset": true,
}

// prefixAssignment is one VAR=value assignment prefix on a
// function call (`x=$HOME f`): visible inside the body, restored
// (or unioned with the pre-value, over-approximating) after it.
type prefixAssignment struct {
	name, value string
	append      bool
}

// leadingPrefixAssignments splits a segment's leading keywords
// and assignment prefixes from its command tokens.
func leadingPrefixAssignments(toks []string) ([]prefixAssignment, []string) {
	for len(toks) > 0 {
		switch toks[0] {
		case "then", "else", "do", "elif", "if", "while", "until", "!", "coproc":
			toks = toks[1:]
			continue
		}
		break
	}
	var assigns []prefixAssignment
	for len(toks) > 0 {
		if m := varAssignmentRe.FindStringSubmatch(toks[0]); m != nil {
			assigns = append(assigns, prefixAssignment{name: m[1], value: m[2]})
			toks = toks[1:]
			continue
		}
		if m := appendAssignmentRe.FindStringSubmatch(toks[0]); m != nil {
			assigns = append(assigns, prefixAssignment{name: m[1], value: m[2], append: true})
			toks = toks[1:]
			continue
		}
		break
	}
	return assigns, toks
}

type functionCall struct {
	args   []string
	prefix []prefixAssignment
}

// collectFunctionInfo gathers function definitions and calls
// from a segment list, recursing into statically-known eval
// strings (a function defined or called inside eval is still a
// definition/call for capture purposes).
func collectFunctionInfo(segs []segmentInfo, expandVars map[string][]string, ctx *checkCtx, depth int, defs map[string]bool, calls *[]functionCall, collectCalls bool) {
	if depth > 8 {
		return
	}
	for i, seg := range segs {
		if name, ok := functionDefName(seg); ok {
			if !collectCalls {
				defs[name] = true
			}
			continue
		}
		prefix, cmd := leadingPrefixAssignments(mergeGluedBacktickWords(seg.toks))
		if len(cmd) == 0 {
			continue
		}
		if filepath.Base(cmd[0]) == "eval" && len(cmd) > 1 {
			codes, _, _ := evalCodeAlternatives(cmd[1:], expandVars, ctx)
			for _, code := range codes {
				collectFunctionInfo(splitSegmentInfos(tokenize(code)),
					expandVars, ctx, depth+1, defs, calls, collectCalls)
			}
			continue
		}
		if !collectCalls || !defs[filepath.Base(cmd[0])] || cmd[0] != filepath.Base(cmd[0]) {
			continue
		}
		var args []string
		seq := i
		endsProducer := false
		for j := 1; j < len(cmd); j++ {
			tok := cmd[j]
			if j == len(cmd)-1 && strings.HasSuffix(tok, "$") &&
				!strings.HasSuffix(tok, "$$") &&
				len(seg.sepsAfter) > 0 && seg.sepsAfter[0] == "(" {
				// f $(echo $HOME) / f "$(echo $HOME)": the
				// substitution is the following segment(s).
				tok = foldProducerWord(tok, segs, i, expandVars, ctx, depth, &seq)
				endsProducer = true
			}
			args = append(args, tok)
		}
		readings := [][]string{args}
		if endsProducer {
			// Arguments after the producer are further
			// call arguments or a glued suffix (round
			// 12 P2): every reading is a possible call.
			readings = continuationArgReadings(segs, i, readings,
				expandVars, ctx, depth, &seq)
		}
		for _, reading := range readings {
			var filtered []string
			for j := 0; j < len(reading); j++ {
				tok := reading[j]
				if tok == ">" || tok == ">>" || tok == "<" || tok == "<<" || tok == "<<<" {
					j++ // redirection operator and its target
					continue
				}
				if strings.HasPrefix(tok, ">") || strings.HasPrefix(tok, "<") {
					continue
				}
				filtered = append(filtered, tok)
			}
			*calls = append(*calls, functionCall{args: filtered, prefix: prefix})
		}
	}
}

// applyFunctionPositionals records function-call arguments as the
// positional parameters and assignment prefixes as visible
// variables (review fix round 5 P2: `f() { cat $x/...; };
// x=$HOME f`). The body segments are checked at the definition
// point, before any call segment, so the arguments and prefixes
// of every statically-known call are unioned and applied before
// the segment loop and again at each definition point (an
// over-approximation: a top-level $1 use before the definition
// is checked against the call arguments too — the safe
// direction, like the substitution pre-pass). Arguments are
// expanded against the pre-pass variables, so
// `f() { cat $1/.orion/config.json; }; x=$HOME; f $x` is caught.
func applyFunctionPositionals(segs []segmentInfo, vars, expandVars map[string][]string, ctx *checkCtx) {
	defs := map[string]bool{}
	var calls []functionCall
	collectFunctionInfo(segs, expandVars, ctx, 0, defs, &calls, false)
	if len(defs) == 0 {
		return
	}
	collectFunctionInfo(segs, expandVars, ctx, 0, defs, &calls, true)
	if len(calls) == 0 {
		return
	}
	// Each call's arguments expand to field sequences (a split
	// argument contributes one positional per field, review fix
	// round 6 P2); positions union across calls and sequences.
	var seqs [][]string
	for _, call := range calls {
		callSeqs, overflow := argFieldSequences(call.args, expandVars, ctx)
		if overflow {
			fields, maxLen := argFieldUnion(call.args, expandVars, ctx)
			for _, f := range fields {
				seq := make([]string, maxLen)
				for i := range seq {
					seq[i] = f
				}
				callSeqs = append(callSeqs, seq)
			}
		}
		seqs = append(seqs, callSeqs...)
	}
	setPositionalSequences(vars, seqs, false, false)
	// Assignment prefixes: union each prefix value with the
	// variable's other possible values (pre-value and other
	// call sites), so the body and any later use see them all.
	for _, call := range calls {
		for _, a := range call.prefix {
			var values []string
			if strings.Contains(a.value, "$(") || strings.Contains(a.value, "`") ||
				strings.Contains(a.value, "$[") {
				values = captureAltsUnsplit(a.value, expandVars, ctx)
			} else {
				// A prefix value does not word-split.
				for _, fields := range wordFieldAlternatives(a.value, expandVars, ctx) {
					values = append(values, strings.Join(fields, " "))
				}
			}
			if a.append {
				prev, ok := rawAlternatives(expandVars, a.name)
				if !ok {
					prev = []string{""}
				}
				var appended []string
				for _, p := range prev {
					for _, v := range values {
						if p == unknownAlt || p == overflowAlt || v == unknownAlt || v == overflowAlt {
							appended = append(appended, unknownAlt)
						} else {
							appended = append(appended, p+v)
						}
					}
				}
				values = appended
			}
			unionVarAlts(vars, a.name, values)
		}
	}
}

// captureScope is one lexical scope whose assignments are definite
// inside it and unioned with the pre-scope values on exit.
// Branch scopes (if/case, review fix round 5) additionally record
// each branch's outcome: at an else/elif/case-arm boundary the
// current values are saved as one possible outcome and the
// variables reset to the branch base (the values after the
// condition/subject), so alternatives union instead of the last
// branch replacing the earlier ones. The pre-branch value is an
// outcome only when the construct is not exhaustive (no else /
// no *) arm) or a branch may not assign (its outcome then still
// holds the base value).
type captureScope struct {
	kind     string // subshell, brace, if, while, until, for, select, case
	snapshot map[string][]string
	definite map[string]bool // keep current value on exit (loop/read variable)
	restore  map[string]bool // keep snapshot value on exit (positionals, locals)
	// Branch tracking (if/case).
	branches          []map[string][]string // completed branch outcomes
	branchBase        map[string][]string   // values at branch start
	branchSeen        bool                  // a then/arm has started
	exhaustive        bool                  // else / *) arm present
	phase             string                // case: subject/pattern/body
	awaitingThen      bool                  // elif condition seen, then pending
	patternExhaustive bool                  // current case pattern contains *
	// Function-body scope (review fix round 6): registering the
	// body when this scope closes lets call sites re-check it
	// with call-time variable state.
	funcName    string
	funcDefIdx  int
	funcReplace bool
	funcSkip    bool
	// Function-table scoping (review fix round 7): the table
	// at scope entry, per-branch outcomes and the branch base,
	// merged like the variables — a definition or `unset -f`
	// inside a conditional/loop/branch scope unions with the
	// pre-scope table instead of replacing/deleting outright,
	// and a subshell restores it.
	funcSnapshot   map[string][]functionBody
	funcBranches   []map[string][]functionBody
	funcBranchBase map[string][]functionBody
	funcUnion      bool // conditional brace group: union with snapshot
	funcRestore    bool // pipeline/background brace group: restore snapshot
}

// functionBody is a statically-known function definition body:
// its segments and heredoc-read associations, re-checked at
// every call site with the call-time variables (review fix
// round 6 P2: a function defined in a known eval, or normally,
// and called after an assignment must see that assignment).
type functionBody struct {
	segs      []segmentInfo
	readAssoc map[int]readAssoc
	subshell  bool // body is a subshell: assignments do not persist
	sig       string
}

func functionBodySig(segs []segmentInfo) string {
	var b strings.Builder
	for _, seg := range segs {
		b.WriteString(strings.Join(seg.sepsBefore, " "))
		b.WriteByte(0)
		b.WriteString(strings.Join(seg.toks, " "))
		b.WriteByte(0)
	}
	return b.String()
}

func copyFuncs(funcs map[string][]functionBody) map[string][]functionBody {
	out := make(map[string][]functionBody, len(funcs))
	for k, v := range funcs {
		out[k] = append([]functionBody(nil), v...)
	}
	return out
}

// registerFunction records a function body alternative. A
// definite top-level definition replaces earlier bodies; a
// conditional or nested one unions with them.
func (s *captureState) registerFunction(name string, body functionBody, replace bool) {
	if s.funcs == nil {
		s.funcs = map[string][]functionBody{}
	}
	if replace {
		s.funcs[name] = []functionBody{body}
		return
	}
	for _, existing := range s.funcs[name] {
		if existing.sig == body.sig {
			return
		}
	}
	if len(s.funcs[name]) >= 16 {
		s.evalOverflow = true // too many body alternatives: fail closed
		return
	}
	s.funcs[name] = append(s.funcs[name], body)
}

type captureState struct {
	scopes       []captureScope
	readAssoc    map[int]readAssoc
	segs         []segmentInfo
	prevSeg      *segmentInfo
	pendingFn    bool                // previous segment was a function definition header
	expandVars   map[string][]string // pre-pass vars for function call expansion
	expandCtx    *checkCtx
	evalDepth    int
	evalOverflow bool         // eval alternatives past the bound: fail closed
	skipSegs     map[int]bool // array element segments, already captured
	arithSegs    map[int]bool // ((...)) / $((...)) expression segments (round 21 P2)
	// Function registry for call-time re-checking.
	funcs            map[string][]functionBody
	traps            []trapAction // statically-known trap actions, checked at the end
	trapBlocked      bool         // a non-EXIT trap action was blocked at propagation time
	deferredSegs     []int        // background compound segments, re-checked at the end
	curIdx           int
	pendingFnName    string
	pendingFnDefIdx  int
	pendingFnReplace bool
	pendingFnSkip    bool
	// Bash namerefs (declare -n ref=x, round 7 P3): ref is
	// stored as the raw expansion $x so uses resolve against
	// the target's current value, and assignments through ref
	// are mirrored to the target.
	namerefs map[string]namerefInfo
	// Coproc body tracking: segments of a coproc compound run
	// asynchronously, so they are re-checked with the final
	// variable state like a background compound.
	coprocDepth       int
	pendingCoprocBody bool
	joinSeq           int // synthetic joined-positional variables
	// pendingSuffixes are assignment values ending in a command
	// substitution whose glued suffix (`x=$(echo $HOME)/.orion`)
	// arrives as the segment after the producer: the suffix
	// reading unions with the captured value (the segment may
	// instead be the next command, `x=$(echo hi) ls`).
	pendingSuffixes []pendingSuffix
	// pendingFoldSuffix is a glued suffix that is itself a
	// command substitution, applied by the producer fold.
	pendingFoldSuffix *pendingSuffix
	// pendingCmd is a command whose last word opens a producer
	// substitution (`printf -v x '%s%s' "$(echo /tmp)" ...`):
	// the words after the producer are further arguments (or a
	// glued suffix of the last word), so capture is delayed
	// until the continuation segment and then run on every
	// glued/separate reading (round 12 P2). lastCmdReadings
	// holds the combined readings of the segment just
	// processed, for producer-output capture.
	pendingCmd *pendingCommand
	// prefixRestores are the pre-segment values of
	// assignment-prefix names before a regular command
	// (`IFS= read -r e <<< "$c"`): the prefix applies
	// only to that command's capture and is restored
	// after it, as in the shell. Recording it as a
	// definite assignment left IFS empty for every
	// later split and lost the read-captured value
	// (round 17 P2).
	prefixRestores []prefixRestore
	// recordedTokCounts counts tokens whose parameter-assign
	// and arithmetic side effects were already recorded
	// during this segment's capture (sequential assignment
	// prefixes), so the segment-end pass does not record
	// them twice (round 20 P2).
	recordedTokCounts map[string]int
	// trapPropDepth bounds recursive non-EXIT trap
	// assignment propagation (round 20 P3).
	trapPropDepth   int
	lastCmdReadings [][]string
	lastCmdOptional bool
}

type pendingCommand struct {
	seg         int // continuation segment index
	readings    [][]string
	conditional bool
	idx         int // segment the command started in
	segInfo     segmentInfo
	coproc      bool
}

type pendingSuffix struct {
	seg  int
	name string
	alts []string
}

// trapAction is one statically-known trap action for one
// signal. EXIT (and 0) actions run after the command; every
// other signal's action may run before a later segment, so
// its assignments propagate into subsequent state (round 20
// P3). lastPropSig is the variable-state signature the
// action was last propagated against.
type trapAction struct {
	code        string
	signal      string // normalized; "?" = unknown signal
	lastPropSig string
}

type namerefInfo struct {
	target      string // variable name or element key a[5]; "" = unknown
	conditional bool   // declaration may not have run
}

func newCaptureState(readAssoc map[int]readAssoc, segs []segmentInfo) *captureState {
	return &captureState{readAssoc: readAssoc, segs: segs, funcs: map[string][]functionBody{}}
}

func snapshotVars(vars map[string][]string) map[string][]string {
	out := make(map[string][]string, len(vars))
	for k, v := range vars {
		out[k] = v
	}
	return out
}

func (s *captureState) pushScope(kind string, vars map[string][]string) {
	scope := captureScope{
		kind:         kind,
		snapshot:     snapshotVars(vars),
		definite:     map[string]bool{},
		restore:      map[string]bool{},
		funcSnapshot: copyFuncs(s.funcs),
	}
	if kind == "case" {
		scope.phase = "subject"
	}
	if s.pendingFn {
		scope.funcName = s.pendingFnName
		scope.funcDefIdx = s.pendingFnDefIdx
		scope.funcReplace = s.pendingFnReplace
		scope.funcSkip = s.pendingFnSkip
		s.pendingFn = false
		s.pendingFnName = ""
	}
	s.scopes = append(s.scopes, scope)
}

// findScope returns the index of the innermost scope of kind, or -1.
func (s *captureState) findScope(kind string) int {
	for i := len(s.scopes) - 1; i >= 0; i-- {
		if s.scopes[i].kind == kind {
			return i
		}
	}
	return -1
}

// popAbove merges and removes scopes nested inside scopes[idx].
func (s *captureState) popAbove(idx int, vars map[string][]string) {
	for j := len(s.scopes) - 1; j > idx; j-- {
		s.mergeScope(s.scopes[j], vars)
	}
	s.scopes = s.scopes[:idx+1]
}

// startBranch begins a new branch of the if/case scope at idx:
// the completed branch's values become one possible outcome and
// the variables reset to the branch base, so the next branch
// starts from the pre-branch values and alternatives union at
// the scope merge instead of replacing each other.
func (s *captureState) startBranch(idx int, vars map[string][]string, exhaustive bool) {
	scope := &s.scopes[idx]
	if exhaustive {
		scope.exhaustive = true
	}
	if !scope.branchSeen {
		scope.branchSeen = true
		scope.branchBase = snapshotVars(vars)
		scope.funcBranchBase = copyFuncs(s.funcs)
		return
	}
	scope.branches = append(scope.branches, snapshotVars(vars))
	scope.funcBranches = append(scope.funcBranches, copyFuncs(s.funcs))
	for k := range vars {
		delete(vars, k)
	}
	for k, v := range scope.branchBase {
		vars[k] = v
	}
	s.funcs = copyFuncs(scope.funcBranchBase)
}

// armTerminator reports whether separators contain a case-arm
// terminator (;; or ;& / ;;&).
func armTerminator(seps []string) bool {
	for i := 0; i+1 < len(seps); i++ {
		if seps[i] == ";" && (seps[i+1] == ";" || seps[i+1] == "&") {
			return true
		}
	}
	return false
}

// unionFuncTables merges function-table outcomes: every body
// any outcome defines stays possible (review fix round 7).
func (s *captureState) unionFuncTables(tables ...map[string][]functionBody) map[string][]functionBody {
	merged := map[string][]functionBody{}
	for _, table := range tables {
		for name, bodies := range table {
			for _, body := range bodies {
				found := false
				for _, existing := range merged[name] {
					if existing.sig == body.sig {
						found = true
					}
				}
				if found {
					continue
				}
				if len(merged[name]) >= 16 {
					s.evalOverflow = true // too many body alternatives: fail closed
					continue
				}
				merged[name] = append(merged[name], body)
			}
		}
	}
	return merged
}

// mergeScope unions the current values with the scope snapshot:
// after the scope, a variable may hold either what it held before
// or what the scope assigned (definite variables keep the scope
// value, restored variables keep the snapshot value). A branch
// scope unions every branch outcome instead (plus the branch
// base when the construct is not exhaustive).
func (s *captureState) mergeScope(scope captureScope, vars map[string][]string) {
	// Function-table merge (review fix round 7): definitions
	// and `unset -f` inside a scope take effect inside it and
	// union with the pre-scope table on exit when the scope
	// may not have run (branch, loop, conditional brace,
	// function body at its definition point); a subshell or
	// pipeline/background group restores the pre-scope table;
	// an ordinary brace group keeps the current table (its
	// conditionality, if any, comes from an enclosing scope).
	switch {
	case scope.funcRestore || (scope.kind == "subshell" && scope.funcName == ""):
		s.funcs = copyFuncs(scope.funcSnapshot)
	case scope.branchSeen && (scope.kind == "if" || scope.kind == "case"):
		outcomes := append(append([]map[string][]functionBody{}, scope.funcBranches...),
			copyFuncs(s.funcs))
		if !scope.exhaustive {
			base := scope.funcBranchBase
			if base == nil {
				base = scope.funcSnapshot
			}
			outcomes = append(outcomes, base)
		}
		if scope.funcName != "" {
			outcomes = append(outcomes, scope.funcSnapshot)
		}
		s.funcs = s.unionFuncTables(outcomes...)
	case scope.funcName != "" || scope.funcUnion ||
		scope.kind == "for" || scope.kind == "while" ||
		scope.kind == "until" || scope.kind == "select":
		s.funcs = s.unionFuncTables(scope.funcSnapshot, s.funcs)
	}
	if scope.funcName != "" && !scope.funcSkip {
		// A definition in a pipeline/background component runs
		// in a subshell and does not persist.
		pipelined := s.curIdx < len(s.segs) &&
			(hasSep(s.segs[s.curIdx].sepsBefore, "|") ||
				hasSep(s.segs[s.curIdx].sepsBefore, "&"))
		if !pipelined && scope.funcDefIdx+1 <= s.curIdx && s.curIdx <= len(s.segs) {
			bodySegs := s.segs[scope.funcDefIdx+1 : s.curIdx]
			assoc := map[int]readAssoc{}
			for i := range bodySegs {
				if a, ok := s.readAssoc[scope.funcDefIdx+1+i]; ok {
					if a.producerIdx > scope.funcDefIdx && a.producerIdx < s.curIdx {
						a.producerIdx -= scope.funcDefIdx + 1
					} else if a.producerIdx != 0 {
						a.producerIdx = 0
						a.lines = nil
					}
					assoc[i] = a
				}
			}
			s.registerFunction(scope.funcName, functionBody{
				segs:      bodySegs,
				readAssoc: assoc,
				subshell:  scope.kind == "subshell",
				sig:       functionBodySig(bodySegs),
			}, scope.funcReplace)
		}
	}
	if scope.branchSeen && (scope.kind == "if" || scope.kind == "case") {
		outcomes := append(append([]map[string][]string{}, scope.branches...),
			snapshotVars(vars))
		if !scope.exhaustive {
			base := scope.branchBase
			if base == nil {
				base = scope.snapshot
			}
			outcomes = append(outcomes, base)
		}
		keys := map[string]bool{}
		for _, outcome := range outcomes {
			for k := range outcome {
				keys[k] = true
			}
		}
		for k := range scope.snapshot {
			keys[k] = true
		}
		for k := range keys {
			if scope.restore[k] {
				if v, ok := scope.snapshot[k]; ok {
					vars[k] = v
				} else {
					delete(vars, k)
				}
				continue
			}
			var alts []string
			for _, outcome := range outcomes {
				if v, ok := outcome[k]; ok {
					alts = append(alts, altsOfTokens(v)...)
				} else if _, inBase := scope.branchBase[k]; inBase {
					alts = append(alts, "") // unset in this branch
				} else if _, inSnap := scope.snapshot[k]; inSnap {
					alts = append(alts, "")
				} else {
					alts = append(alts, unknownAlt)
				}
			}
			setVarAlts(vars, k, alts)
		}
		return
	}

	keys := map[string]bool{}
	for k := range scope.snapshot {
		keys[k] = true
	}
	for k := range vars {
		keys[k] = true
	}
	for k := range keys {
		if scope.restore[k] {
			if v, ok := scope.snapshot[k]; ok {
				vars[k] = v
			} else {
				delete(vars, k)
			}
			continue
		}
		cur, curOK := vars[k]
		if scope.definite[k] && curOK {
			continue
		}
		snap, snapOK := scope.snapshot[k]
		if curOK && snapOK {
			curAlts, snapAlts := altsOfTokens(cur), altsOfTokens(snap)
			if strings.Join(curAlts, "\x00") == strings.Join(snapAlts, "\x00") {
				continue
			}
			setVarAlts(vars, k, append(snapAlts, curAlts...))
		} else if curOK {
			setVarAlts(vars, k, append([]string{unknownAlt}, altsOfTokens(cur)...))
		} else {
			setVarAlts(vars, k, append(altsOfTokens(snap), ""))
		}
	}
}

// popScope merges and removes the innermost scope of one of the
// given kinds (and any scopes nested inside it).
func (s *captureState) popScope(vars map[string][]string, kinds ...string) {
	for i := len(s.scopes) - 1; i >= 0; i-- {
		for _, kind := range kinds {
			if s.scopes[i].kind == kind {
				for j := len(s.scopes) - 1; j >= i; j-- {
					s.mergeScope(s.scopes[j], vars)
				}
				s.scopes = s.scopes[:i]
				return
			}
		}
	}
}

// finish merges any scopes left open at the end of the command.
func (s *captureState) finish(vars map[string][]string) {
	s.curIdx = len(s.segs)
	if s.pendingCmd != nil {
		pending := s.pendingCmd
		s.pendingCmd = nil
		// No continuation segment arrived (the producer was
		// the last word): capture the delayed command as it
		// stands. ctx is unavailable here; a fresh one is
		// used, which still captures literal forms (the
		// producer synthetics are already in vars).
		s.captureCommandReadings(pending, pending.readings, vars, nil)
	}
	s.restorePrefixAssignments(vars)
	for j := len(s.scopes) - 1; j >= 0; j-- {
		s.mergeScope(s.scopes[j], vars)
	}
	s.scopes = nil
}

func (s *captureState) markDefinite(name string) {
	if len(s.scopes) > 0 {
		s.scopes[len(s.scopes)-1].definite[name] = true
	}
}

// process records every statically-known assignment capture in one
// segment into vars, in segment order, before the segment itself
// is checked.
// isCoprocSegment reports whether a segment runs a coproc
// command (`coproc f`, `coproc cat ...`, `coproc NAME { ...; }`).
func isCoprocSegment(seg segmentInfo) bool {
	toks := seg.toks
	for len(toks) > 0 {
		switch toks[0] {
		case "then", "else", "do", "elif", "if", "while", "until", "!":
			toks = toks[1:]
			continue
		}
		break
	}
	toks = skipAssignments(toks)
	return len(toks) > 0 && toks[0] == "coproc"
}

// process captures one segment and returns its command tokens
// (assignment prefixes stripped, substitution fold applied),
// for producer-output capture inside a substitution.
// applyPendingFoldSuffix unions a glued substitution suffix
// (folded to a synthetic reference, an arithmetic number or an
// unknown substitution) onto the assignment it continues, and
// names it as the fold assignment so a further glued suffix
// after this producer chains the same way (round 11 P2,
// double-producer concatenation).
func (s *captureState) applyPendingFoldSuffix(folded string, rawTexts []string, vars map[string][]string, ctx *checkCtx, foldAssignName *string) {
	if s.pendingFoldSuffix == nil {
		return
	}
	pending := s.pendingFoldSuffix
	s.pendingFoldSuffix = nil
	// A quoted producer suffix (`x=$(echo /tmp)"$(echo
	// " $HOME")"`) folds to a token still carrying the
	// retained opening quote (`"${__orion_producerN}`): the
	// quote is syntax of that component, and keeping it made
	// the concatenated value one quoted field, losing the
	// producer whitespace as a field boundary (round 12 P2).
	// The synthetic reference already holds the exact output,
	// whitespace included, so the quote is dropped.
	folded = stripSyntacticQuotes(folded)
	alts := append([]string(nil), pending.alts...)
	for _, alt := range pending.alts {
		if alt != unknownAlt && alt != overflowAlt {
			alts = append(alts, alt+folded)
			// The concatenation may be eval code whose
			// quotes are data (`c=$(echo 'x=')"$(echo
			// '"/tmp $HOME"')"`): the raw producer text
			// is a further alternative (round 12 P2).
			alts = append(alts, codeConcatAlts(alt, rawTexts, vars, ctx)...)
		}
	}
	setVarAlts(vars, pending.name, alts)
	if i := strings.IndexByte(pending.name, '['); i > 0 {
		unionVarAlts(vars, pending.name[:i], alts)
	}
	*foldAssignName = pending.name
}

func (s *captureState) process(idx int, seg segmentInfo, vars map[string][]string, ctx *checkCtx) []string {
	s.curIdx = idx
	s.recordedTokCounts = nil
	s.lastCmdReadings = nil
	s.lastCmdOptional = false
	if s.pendingCmd == nil {
		// An assignment prefix before the previous
		// segment's regular command applied only to
		// that command (`IFS= read ...`): restore the
		// pre-prefix values before this segment, as
		// the shell does (round 17 P2). A delayed
		// producer-continuation command keeps its
		// prefix until its capture below.
		s.restorePrefixAssignments(vars)
	}
	if s.pendingCmd != nil && idx > s.pendingCmd.seg {
		// The continuation segment was consumed another way
		// (array element, case pattern): capture the delayed
		// command as it stands before this segment is checked.
		pending := s.pendingCmd
		s.pendingCmd = nil
		s.captureCommandReadings(pending, pending.readings, vars, ctx)
		s.restorePrefixAssignments(vars)
	}
	// A non-EXIT trap action may run before this segment
	// (DEBUG before every command, ERR/RETURN/a signal
	// between commands): union its assignment/eval effects
	// into the state this segment is captured and checked
	// against (round 20 P3). An EXIT trap fires after the
	// command, so it does not propagate.
	s.propagateTraps(vars, ctx)
	// A coproc runs asynchronously in a subshell (round 7 P3):
	// its segment (and compound body segments) are re-checked
	// at the end with the final variable state, like a
	// background compound, so `coproc f; x=$HOME` and
	// `coproc { cat $x/...; }; x=$HOME` are refused.
	coprocSeg := isCoprocSegment(seg)
	if s.coprocDepth > 0 {
		s.deferredSegs = append(s.deferredSegs, idx)
		for _, sep := range seg.sepsBefore {
			switch sep {
			case "{", "(":
				s.coprocDepth++
			case "}", ")":
				s.coprocDepth--
			}
		}
		if s.coprocDepth < 0 {
			s.coprocDepth = 0
		}
	}
	if coprocSeg {
		s.deferredSegs = append(s.deferredSegs, idx)
		if hasSep(seg.sepsAfter, "{") || hasSep(seg.sepsAfter, "(") {
			s.coprocDepth = 1
			s.pendingCoprocBody = true
		}
	}
	// A background compound (`{ cat $x/...; } & x=$HOME`,
	// `(cat $x/...) & ...`) runs concurrently with what
	// follows, so its segments are re-checked at the end with
	// the final variable state, like a trap action.
	if hasSep(seg.sepsAfter, "&") {
		s.deferredSegs = append(s.deferredSegs, idx)
	}
	if hasSep(seg.sepsBefore, "&") &&
		(hasSep(seg.sepsBefore, "}") || hasSep(seg.sepsBefore, ")")) {
		depth := 0
		for j := idx - 1; j >= 0; j-- {
			for _, sep := range s.segs[j].sepsBefore {
				switch sep {
				case "}", ")":
					depth++
				case "{", "(":
					depth--
				}
			}
			if depth < 0 {
				for k := j; k < idx; k++ {
					s.deferredSegs = append(s.deferredSegs, k)
				}
				break
			}
		}
	}
	// Scope entry/exit from the separators before this segment, in
	// order: `(x=1); (y=2)` pops the first subshell and pushes the
	// second before y's segment is captured. The `()` of a
	// function definition header is not a subshell.
	sepsBefore := seg.sepsBefore
	if s.pendingFn && len(sepsBefore) >= 2 && sepsBefore[0] == "(" && sepsBefore[1] == ")" {
		sepsBefore = sepsBefore[2:]
	}
	for _, sep := range sepsBefore {
		switch sep {
		case "(":
			s.pushScope("subshell", vars)
		case ")":
			s.popScope(vars, "subshell")
		case "{":
			// A brace group is a merging scope when it is a
			// function body or runs conditionally (after
			// &&/||/|, or inside another scope); an ordinary
			// top-level group keeps its assignments definite.
			wasPendingFn := s.pendingFn
			conditionalBrace := hasSep(seg.sepsBefore, "&&") ||
				hasSep(seg.sepsBefore, "||") || hasSep(seg.sepsBefore, "|")
			// A brace group in a pipeline or the background
			// runs in a subshell: definitions and `unset -f`
			// inside it do not persist (round 7). The closing
			// brace is ahead, so look for it.
			pipelineBrace := false
			if !wasPendingFn {
				depth := 1
				for j := idx; j < len(s.segs) && depth > 0; j++ {
					for _, sep := range s.segs[j].sepsAfter {
						switch sep {
						case "{":
							depth++
						case "}":
							depth--
							if depth == 0 && (hasSep(s.segs[j].sepsAfter, "|") ||
								hasSep(s.segs[j].sepsAfter, "&")) {
								pipelineBrace = true
							}
						}
					}
				}
			}
			if wasPendingFn || len(s.scopes) > 0 || conditionalBrace ||
				pipelineBrace || s.pendingCoprocBody {
				s.pushScope("brace", vars)
				top := &s.scopes[len(s.scopes)-1]
				top.funcUnion = conditionalBrace
				top.funcRestore = pipelineBrace || s.pendingCoprocBody
				s.pendingCoprocBody = false
				if wasPendingFn {
					top := &s.scopes[len(s.scopes)-1]
					for _, name := range []string{"1", "2", "3", "4", "5", "6", "7", "8", "9", "@", "*"} {
						top.restore[name] = true
					}
				}
			}
			s.pendingFn = false
			s.pendingFnName = ""
		case "}":
			s.popScope(vars, "brace")
		}
	}

	// An arithmetic segment (`((i++))`, the body of
	// `$((i++))`): its inc/dec and assignment side effects
	// update the variable for later segments (round 20 P2).
	// Recorded inside the subshell scopes the parens push,
	// so the scope merge unions with the pre-value, as it
	// does for an assignment there. The expression may span
	// several segments: the tokenizer splits at the
	// arithmetic `&`/`|`/`&&`/`||` operators (`((i&=1))`
	// is segments `i` and `=1`), at the `;` of a for-header,
	// and at inner parentheses (`(( (i-=1)<9 ))` is segments
	// `i-=1` and `<9`, round 22 P2: only `+=` was recorded
	// there, through the shell append capture), and at a
	// newline inside the expression (`(( (i-=1)\n<9 ))`,
	// round 23 P2: newline/CRLF is whitespace there), so the
	// parts are rejoined here by paren depth and every
	// segment of the expression is marked arithmetic, so
	// the shell-assignment capture below does not re-read
	// `i+=1` as a string append and corrupt the recorded
	// value (`i` 0 -> 1 -> "11", round 21 P2).
	arithSeg := s.arithSegs[idx]
	if !arithSeg {
		// The opener is two adjacent `(` separators; a
		// newline/CR after them (or between inner parens)
		// is whitespace inside the arithmetic context
		// (`((\n(i-=1)<9))`, round 23 P2), while a newline
		// between the two parens is nested subshells
		// (`(\n(x=$HOME))`), not arithmetic. An empty
		// for-header clause puts a `;` between the opener
		// and the first real segment (`for ((; i<2;
		// i+=1))`, `for ((;;i+=1))`, round 24 P2): the
		// clause separators are part of the header, and
		// each empty clause seeds a part so the header's
		// effects still union with the pre-values.
		depth, emptyClauses, opener := 0, 0, false
		for p := 0; p+1 < len(seg.sepsBefore) && !opener; p++ {
			if seg.sepsBefore[p] != "(" || seg.sepsBefore[p+1] != "(" {
				continue
			}
			d, semis, ok := 0, 0, true
			for _, sep := range seg.sepsBefore[p+2:] {
				switch sep {
				case "(":
					d++
				case ";":
					semis++
				case "\n", "\r":
				default:
					ok = false
				}
			}
			if ok {
				depth, emptyClauses, opener = d, semis, true
			}
		}
		if opener {
			parts := make([]string, emptyClauses)
			part := strings.Repeat("(", depth)
			end := -1
			var finalAfter []string
		scan:
			for j := idx; j < len(s.segs) && j-idx <= 64; j++ {
				if j > idx || part == strings.Repeat("(", depth) {
					part += strings.Join(s.segs[j].toks, " ")
				}
				after := s.segs[j].sepsAfter
				if len(after) == 0 {
					break
				}
				for k, sep := range after {
					switch sep {
					case "(":
						depth++
						part += "("
					case ")":
						if depth > 0 {
							depth--
							part += ")"
						} else if k+1 < len(after) && after[k+1] == ")" {
							end, finalAfter = j, after[k+2:]
							break scan
						} else {
							break scan
						}
					case "&", "|", "&&", "||":
						part += sep
					case "\n", "\r":
						// A newline (or CRLF) inside
						// ((...))/$((...)) is whitespace
						// (round 23 P2): ordinary
						// multi-line formatting must not
						// abort the rejoin. The closing
						// `))` must still be adjacent, so
						// a subshell close split by a
						// newline still breaks the scan.
						part += " "
					case ";":
						if depth != 0 {
							break scan
						}
						parts = append(parts, part)
						part = ""
					default:
						break scan
					}
				}
			}
			if end >= 0 {
				parts = append(parts, part)
				if s.arithSegs == nil {
					s.arithSegs = map[int]bool{}
				}
				for j := idx; j <= end; j++ {
					s.arithSegs[j] = true
				}
				arithSeg = true
				cond := hasSep(seg.sepsBefore, "&&") || hasSep(seg.sepsBefore, "||") ||
					hasSep(seg.sepsBefore, "|") || hasSep(finalAfter, "|") ||
					hasSep(finalAfter, "&") || coprocSeg || len(parts) > 1
				// A for-header's parts run at different times
				// (init once, condition/step per iteration), so
				// their effects union with the pre-values:
				// definite recording of `for ((i+=1;i<2;i++))`
				// landed i past the element a later use reads.
				for _, expr := range parts {
					recordArithExpr(expr, vars, cond)
				}
			}
		}
	}
	// An old-style arithmetic expansion split by the
	// tokenizer at its `&`/`|` operator (`e=$[i&=1]` is
	// segments `e=$[i` and `=1]`, round 22 P3) or at
	// whitespace before the closing bracket (`e=$[i+=1 ]`
	// is tokens `e=$[i+=1` and `]`, round 24 P2 sibling):
	// rejoin through the closing bracket and record the
	// side effects, marking the continuation segments
	// arithmetic so their fragments are not captured as
	// assignments.
	if !arithSeg {
		for ti := 0; ti < len(seg.toks); ti++ {
			tok := seg.toks[ti]
			at := strings.Index(tok, "$[")
			if at < 0 || strings.Contains(tok[at:], "]") {
				continue
			}
			inner := tok[at+2:]
			for _, rest := range seg.toks[ti+1:] {
				inner += " " + rest
			}
			end := -1
			var finalAfter []string
		oldScan:
			for j := idx; j < len(s.segs) && j-idx <= 64; j++ {
				if j > idx {
					inner += strings.Join(s.segs[j].toks, " ")
				}
				if close := strings.IndexByte(inner, ']'); close >= 0 {
					inner, end, finalAfter = inner[:close], j, s.segs[j].sepsAfter
					break
				}
				after := s.segs[j].sepsAfter
				if len(after) == 0 {
					break
				}
				for _, sep := range after {
					switch sep {
					case "&", "|", "&&", "||", "(", ")":
						inner += sep
					case "\n", "\r":
						// Whitespace inside $[...]
						// too (`e=$[i&=2\n]`, round
						// 23 P2).
						inner += " "
					default:
						break oldScan
					}
				}
			}
			if end >= idx {
				if s.arithSegs == nil {
					s.arithSegs = map[int]bool{}
				}
				for j := idx + 1; j <= end; j++ {
					s.arithSegs[j] = true
				}
				cond := hasSep(seg.sepsBefore, "&&") || hasSep(seg.sepsBefore, "||") ||
					hasSep(seg.sepsBefore, "|") || hasSep(finalAfter, "|") ||
					hasSep(finalAfter, "&") || coprocSeg
				recordArithExpr(inner, vars, cond)
				if end == idx {
					// Merge the consumed tokens back
					// into one word (`e=$[ i+=1 ]`):
					// left split, the capture below
					// re-reads `i+=1` as a shell append
					// assignment and corrupts i (2 ->
					// "21"). The merged token is marked
					// recorded twice (capture + segment
					// end) so its side effect is not
					// recorded again.
					closeTi := ti
					for closeTi+1 < len(seg.toks) &&
						!strings.Contains(seg.toks[closeTi], "]") {
						closeTi++
					}
					merged := strings.Join(seg.toks[ti:closeTi+1], " ")
					seg.toks = append(append(append([]string{},
						seg.toks[:ti]...), merged), seg.toks[closeTi+1:]...)
					if s.recordedTokCounts == nil {
						s.recordedTokCounts = map[string]int{}
					}
					s.recordedTokCounts[merged] += 2
				}
			}
			if end > idx {
				break
			}
		}
	}
	// Sync the function registry before this segment's
	// producer capture: a definition whose closing brace
	// precedes this segment (`f(){ echo "$c"; }; e=$(f)`)
	// registers during the scope handling above, and the
	// producer fold below resolves the call through ctx
	// (round 17 P2).
	ctx.funcs = s.funcs
	// A glued suffix after a substitution assignment unions
	// with the captured value (see pendingSuffixes).
	for len(s.pendingSuffixes) > 0 &&
		s.pendingSuffixes[len(s.pendingSuffixes)-1].seg == idx {
		pending := s.pendingSuffixes[len(s.pendingSuffixes)-1]
		s.pendingSuffixes = s.pendingSuffixes[:len(s.pendingSuffixes)-1]
		mergedToks := mergeGluedBacktickWords(seg.toks)
		if len(mergedToks) == 1 && strings.HasSuffix(mergedToks[0], "$") &&
			!strings.HasSuffix(mergedToks[0], "$$") &&
			!strings.Contains(mergedToks[0], "`") &&
			len(seg.sepsAfter) > 0 && seg.sepsAfter[0] == "(" {
			// The glued suffix is itself a substitution
			// (`x=$(echo /tmp)$(echo " $HOME")`, round 11
			// P2): defer to the producer fold below,
			// which unions the folded synthetic reference
			// instead of the bare $.
			s.pendingFoldSuffix = &pending
			continue
		}
		if len(mergedToks) > 0 {
			// The suffix word's exact alternatives: a
			// backtick producer, a quoted literal or a
			// plain literal glued after the substitution
			// (`x=$(echo /tmp)`echo " $HOME"``,
			// `x=$(echo /tmp)" $HOME"`). Appending the raw
			// first token lost the producer output (only
			// "`echo" was appended) or kept the retained
			// quotes as a quoted field, losing the
			// whitespace boundary either way (round 12
			// P2). The suffix expands at assignment time,
			// as the shell expands it.
			word := mergedToks[0]
			// A suffix word that itself ends in a producer
			// (`x=$(echo /tmp)`echo " $HOME"`$(echo /etc)`):
			// capture the word up to the producer, then
			// chain a further pending suffix for the
			// segment after that producer.
			chainSeg := -1
			if strings.HasSuffix(word, "$") &&
				!strings.HasSuffix(word, "$$") &&
				len(seg.sepsAfter) > 0 && seg.sepsAfter[0] == "(" {
				word = strings.TrimSuffix(word, "$")
				chainSeg = producerContinuationSeg(s.segs, idx)
			}
			exact := gluedWordAlts(word, vars, ctx)
			rawTexts := []string{word}
			rawTexts = append(rawTexts, backtickProducerTexts(word, vars, ctx)...)
			alts := append([]string(nil), pending.alts...)
			for _, alt := range pending.alts {
				if alt == unknownAlt || alt == overflowAlt {
					continue
				}
				for _, suffixAlt := range exact {
					if suffixAlt == unknownAlt || suffixAlt == overflowAlt {
						alts = append(alts, unknownAlt)
					} else {
						alts = append(alts, alt+suffixAlt)
					}
				}
				// Eval code built by concatenation:
				// quotes are data (round 12 P2).
				alts = append(alts, codeConcatAlts(alt, rawTexts, vars, ctx)...)
			}
			setVarAlts(vars, pending.name, alts)
			if i := strings.IndexByte(pending.name, '['); i > 0 {
				unionVarAlts(vars, pending.name[:i], alts)
			}
			if chainSeg >= 0 {
				s.pendingSuffixes = append(s.pendingSuffixes,
					pendingSuffix{seg: chainSeg, name: pending.name, alts: alts})
			}
		}
	}
	toks := seg.toks
	if s.skipSegs[idx] {
		// Array element segment: already captured by the
		// array assignment; scope separators above still
		// applied so the array parens balance.
		s.prevSeg = &seg
		return nil
	}
	// Branch boundaries (review fix round 5): else/elif close
	// the current if-branch as one possible outcome and reset
	// to the branch base; then records the branch base after
	// the condition's own assignments; a case-arm pattern does
	// the same for case. Without this the last branch's
	// definite assignment replaced earlier alternatives before
	// the scope merge could union them.
	patternSeg := false
	if idx := s.findScope("case"); idx >= 0 && s.scopes[idx].phase == "body" &&
		armTerminator(seg.sepsBefore) && len(toks) > 0 && toks[0] != "esac" {
		s.scopes[idx].phase = "pattern"
	}
	if len(toks) > 0 {
		switch toks[0] {
		case "then":
			if idx := s.findScope("if"); idx >= 0 {
				s.popAbove(idx, vars)
				scope := &s.scopes[idx]
				if scope.awaitingThen {
					scope.branchBase = snapshotVars(vars)
					scope.funcBranchBase = copyFuncs(s.funcs)
					scope.awaitingThen = false
				} else if !scope.branchSeen {
					scope.branchSeen = true
					scope.branchBase = snapshotVars(vars)
					scope.funcBranchBase = copyFuncs(s.funcs)
				}
			}
		case "else":
			if idx := s.findScope("if"); idx >= 0 {
				s.popAbove(idx, vars)
				s.startBranch(idx, vars, true)
			}
		case "elif":
			if idx := s.findScope("if"); idx >= 0 {
				s.popAbove(idx, vars)
				s.startBranch(idx, vars, false)
				s.scopes[idx].awaitingThen = true
			}
		}
	}
	// Case subject -> pattern transition (`case $y in ...`,
	// possibly with `in` starting a later segment), then arm
	// pattern segments.
	if idx := s.findScope("case"); idx >= 0 && s.scopes[idx].phase == "subject" &&
		len(toks) > 0 && toks[0] == "in" {
		s.scopes[idx].phase = "pattern"
	}
	if idx := s.findScope("case"); idx >= 0 && s.scopes[idx].phase == "pattern" {
		aboveOK := true
		for j := idx + 1; j < len(s.scopes); j++ {
			if s.scopes[j].kind != "subshell" {
				aboveOK = false
			}
		}
		if aboveOK {
			patternSeg = true
			for _, tok := range toks {
				if tok == "*" {
					s.scopes[idx].patternExhaustive = true
				}
			}
			if hasSep(seg.sepsAfter, ")") {
				s.popAbove(idx, vars)
				exhaustive := s.scopes[idx].patternExhaustive
				s.scopes[idx].patternExhaustive = false
				s.scopes[idx].phase = "body"
				s.startBranch(idx, vars, exhaustive)
			}
		}
	}
	// Construct headers and closers. The header scope snapshot is
	// taken before the header capture (for-list, while-read), and
	// merged at fi/done/esac.
	header := ""
	rest := toks
	for len(rest) > 0 {
		switch rest[0] {
		case "then", "else", "do", "elif", "!":
			rest = rest[1:]
			continue
		}
		break
	}
	if len(rest) > 0 && !patternSeg {
		switch rest[0] {
		case "if", "while", "until", "for", "select", "case":
			header = rest[0]
			s.pushScope(header, vars)
			if header == "case" {
				idx := len(s.scopes) - 1
				hasIn, hasEsac := false, false
				for _, tok := range rest[1:] {
					if tok == "in" {
						hasIn = true
					}
					if tok == "esac" {
						hasEsac = true
					}
					if tok == "*" && hasIn {
						s.scopes[idx].patternExhaustive = true
					}
				}
				if hasEsac {
					s.popScope(vars, "case")
				} else if hasIn {
					s.scopes[idx].phase = "pattern"
					patternSeg = true
					if hasSep(seg.sepsAfter, ")") {
						exhaustive := s.scopes[idx].patternExhaustive
						s.scopes[idx].patternExhaustive = false
						s.scopes[idx].phase = "body"
						s.startBranch(idx, vars, exhaustive)
					}
				}
			}
		case "fi":
			s.popScope(vars, "if")
		case "done":
			s.popScope(vars, "while", "until", "for", "select")
		case "esac":
			s.popScope(vars, "case")
		}
	}
	if fnName, ok := functionDefName(seg); ok && !patternSeg {
		s.pendingFn = true
		s.pendingFnName = fnName
		s.pendingFnDefIdx = idx
		inSubshell := false
		for _, scope := range s.scopes {
			if scope.kind == "subshell" {
				inSubshell = true
			}
		}
		s.pendingFnSkip = inSubshell || hasSep(seg.sepsBefore, "|")
		// A definition replaces the current table entry; the
		// enclosing scope merge unions it with the pre-scope
		// table when the scope may not have run (round 7), so
		// branch/loop redefinition still unions with the prior
		// definition after the construct, while an exhaustive
		// branch redefinition in every arm replaces it. A
		// definition after &&/|| may not run at all, so it
		// unions immediately.
		s.pendingFnReplace = !hasSep(seg.sepsBefore, "&&") && !hasSep(seg.sepsBefore, "||") &&
			!hasSep(seg.sepsBefore, "|") && !hasSep(seg.sepsBefore, "&")
		// Re-apply function-call positionals and assignment
		// prefixes at the definition point: a standalone
		// assignment between the start of the command and the
		// definition must not hide the call-site values from
		// the body segments that follow.
		if s.expandVars != nil {
			applyFunctionPositionals(s.segs, vars, s.expandVars, s.expandCtx)
		}
		s.prevSeg = &seg
		return nil
	}
	if patternSeg {
		for _, tok := range seg.toks {
			s.recordSegmentTok(tok, vars, false)
		}
		s.prevSeg = &seg
		return nil
	}

	// An assignment in this segment may not run at all when the
	// segment is conditional on the previous command's status, is
	// a pipeline component (a subshell in dash), or runs in the
	// background. Conditionality from an enclosing scope is handled
	// by the scope merge instead, so inside the scope the value is
	// definite.
	conditional := hasSep(seg.sepsBefore, "&&") || hasSep(seg.sepsBefore, "||") ||
		hasSep(seg.sepsBefore, "|") || hasSep(seg.sepsAfter, "|") ||
		hasSep(seg.sepsAfter, "&") || coprocSeg

	// A backtick substitution splits across tokens at its spaces
	// (`x=`echo $HOME`` is two tokens): merge glued backtick
	// spans back into whole words so the capture sees each
	// substitution (and a glued sequence of them,
	// `x=`echo /tmp``echo " $HOME"``, round 12 P2). An inner
	// token carrying whitespace, a control character or a
	// backslash was quoted in the source (`printf '/tmp\t%s'`,
	// `echo ' $HOME'`): single-quote it in the merged word so
	// re-tokenizing the inner text keeps those characters as
	// data instead of splitting or unescaping them away
	// (round 10 P2, backtick printf producer).
	rest = mergeGluedBacktickWords(rest)
	endsProducer := len(rest) > 0 &&
		strings.HasSuffix(rest[len(rest)-1], "$") &&
		!strings.HasSuffix(rest[len(rest)-1], "$$") &&
		!strings.HasSuffix(rest[len(rest)-1], `\$`) &&
		len(seg.sepsAfter) > 0 && seg.sepsAfter[0] == "("
	continuationSeg := -1
	if endsProducer {
		continuationSeg = producerContinuationSeg(s.segs, idx)
	}
	// A trailing $ opens a command substitution whose producer
	// segments follow (`x=$(echo $HOME)`, `x=/tmp$(echo " $HOME")`,
	// `x+=$(echo " $HOME")`, `for x in $(echo $HOME); ...`):
	// fold the static producer output back into the word as a
	// synthetic variable holding the exact expanded output
	// alternatives, so the capture below sees the value with
	// its whitespace intact — reconstructing an echo word and
	// re-tokenizing it dropped a leading space in append/concat
	// assignments (round 10 P2). An arithmetic substitution is
	// a number; any other substitution is unknown.
	foldAssignName := ""
	if len(rest) > 0 {
		last := rest[len(rest)-1]
		if strings.HasSuffix(last, "$") && !strings.HasSuffix(last, "$$") &&
			!strings.HasSuffix(last, `\$`) {
			if outputs, arithmetic := substProducerOutputs(s.segs, idx, vars, ctx, s.evalDepth); arithmetic {
				rest = append(append([]string(nil), rest[:len(rest)-1]...), last+"((0))")
				s.applyPendingFoldSuffix(rest[len(rest)-1], nil, vars, ctx, &foldAssignName)
			} else if len(outputs) > 0 {
				s.joinSeq++
				synthetic := "__orion_producer" + strconv.Itoa(s.joinSeq)
				setVarAlts(vars, synthetic, expandedOutputAlts(outputs, vars, ctx))
				rest = append(append([]string(nil), rest[:len(rest)-1]...),
					strings.TrimSuffix(last, "$")+"${"+synthetic+"}")
				probe := strings.TrimSuffix(last, "$") + "x"
				if m := arrayElemAssignRe.FindStringSubmatch(probe); m != nil {
					foldAssignName = m[1] + "[" + m[2] + "]"
				} else if m := varAssignmentRe.FindStringSubmatch(probe); m != nil {
					foldAssignName = m[1]
				} else if m := appendAssignmentRe.FindStringSubmatch(probe); m != nil {
					foldAssignName = m[1]
				}
				s.applyPendingFoldSuffix(rest[len(rest)-1], producerRawTexts(outputs), vars, ctx, &foldAssignName)
			} else if len(seg.sepsAfter) > 0 && seg.sepsAfter[0] == "(" {
				rest = append(append([]string(nil), rest[:len(rest)-1]...), last+"(__orion_unknown__)")
				s.applyPendingFoldSuffix(rest[len(rest)-1], nil, vars, ctx, &foldAssignName)
			}
		}
	}
	if !arithSeg && s.captureArrayAssignment(idx, seg, rest, vars, ctx, conditional) {
		for _, tok := range seg.toks {
			s.recordSegmentTok(tok, vars, conditional)
		}
		s.prevSeg = &seg
		return nil
	}
	if s.pendingCmd != nil && s.pendingCmd.seg == idx {
		// Continuation words of a command that ended in a
		// producer substitution: they are further arguments
		// or a glued suffix of its last word — the tokenizer
		// cannot tell which, so both readings are captured
		// and outcomes union, as elsewhere when tokenizing
		// loses the spacing (round 12 P2, printf -v
		// multi-argument producer capture). The continuation
		// words themselves are not a new command.
		pending := s.pendingCmd
		s.pendingCmd = nil
		readings := s.combineContinuationReadings(pending.readings, rest)
		if endsProducer && continuationSeg >= 0 {
			s.pendingCmd = &pendingCommand{
				seg: continuationSeg, readings: readings,
				conditional: pending.conditional, idx: pending.idx,
				segInfo: pending.segInfo, coproc: pending.coproc,
			}
			s.recordSegToks(seg.toks, vars, conditional, readings[0])
			s.prevSeg = &seg
			return nil
		}
		s.lastCmdReadings = readings
		s.lastCmdOptional = pending.conditional
		s.captureCommandReadings(pending, readings, vars, ctx)
		s.restorePrefixAssignments(vars)
		s.recordSegToks(seg.toks, vars, conditional, readings[0])
		s.prevSeg = &seg
		if len(readings) > 0 {
			return readings[0]
		}
		return nil
	}
	cmd := rest
	if !arithSeg {
		cmd = s.captureLeadingAssignments(rest, vars, ctx, conditional)
	}
	if foldAssignName != "" {
		if alts, ok := rawAlternatives(vars, foldAssignName); ok {
			// Find the segment after the producer: a glued
			// suffix there (`x=$(echo $HOME)/.orion`) is a
			// further possible value.
			depth := 0
			for j := idx + 1; j < len(s.segs); j++ {
				for _, sep := range s.segs[j].sepsBefore {
					switch sep {
					case "(":
						depth++
					case ")":
						depth--
					}
				}
				if depth <= 0 {
					if !hasSep(s.segs[j].sepsBefore, ";") &&
						!hasSep(s.segs[j].sepsBefore, "&&") &&
						!hasSep(s.segs[j].sepsBefore, "||") &&
						!hasSep(s.segs[j].sepsBefore, "|") &&
						!hasSep(s.segs[j].sepsBefore, "&") &&
						len(s.segs[j].toks) > 0 {
						s.pendingSuffixes = append(s.pendingSuffixes,
							pendingSuffix{seg: j, name: foldAssignName, alts: alts})
					}
					break
				}
			}
		}
	}
	// An assignment prefix before export/readonly/local/...
	// (`x=/tmp export y=$HOME`) leaves the keyword as the
	// command word; capture its own assignments too.
	if !arithSeg && len(cmd) > 0 && assignmentKeywords[filepath.Base(cmd[0])] {
		cmd = s.captureLeadingAssignments(cmd, vars, ctx, conditional)
	}
	// `command set -- ...` / `builtin eval ...` run the builtin
	// itself (dash/bash-verified), so capture through the
	// wrapper. `command -v/-V` only queries and captures
	// nothing.
	for len(cmd) > 1 && (cmd[0] == "command" || cmd[0] == "builtin") {
		if cmd[1] == "-v" || cmd[1] == "-V" {
			break
		}
		cmd = cmd[1:]
		for len(cmd) > 0 && (cmd[0] == "-p" || cmd[0] == "--") {
			cmd = cmd[1:]
		}
		if len(cmd) > 0 && assignmentKeywords[filepath.Base(cmd[0])] {
			cmd = s.captureLeadingAssignments(cmd, vars, ctx, conditional)
		}
	}
	if endsProducer && continuationSeg >= 0 && len(cmd) > 0 {
		// The command continues after the producer: delay
		// its capture until the continuation segment, so
		// arguments after the producer are captured too
		// (`printf -v x '%s%s' "$(echo /tmp)" " $HOME"`,
		// round 12 P2). The producer segments in between
		// still see the pre-command variable state, as in
		// the shell. Returning nil tells producer-output
		// capture this segment produces nothing yet.
		s.pendingCmd = &pendingCommand{
			seg: continuationSeg, readings: [][]string{cmd},
			conditional: conditional, idx: idx, segInfo: seg,
			coproc: coprocSeg,
		}
		s.recordSegToks(seg.toks, vars, conditional, cmd)
		s.prevSeg = &seg
		return nil
	}
	s.captureCommand(cmd, idx, seg, vars, ctx, conditional, coprocSeg)
	// The prefix stays recorded through this segment's own
	// check (`x=rm $x -rf /` resolves the command word
	// against it); the next segment's process restores it.
	// A trap/eval argument is code, not an expansion that
	// runs now (`trap 'f="${!d[++i]}"' DEBUG`): the
	// tokenizer strips the single quotes, so it cannot be
	// told from the double-quoted form that does expand at
	// definition time. Record its side effects unioned
	// with the pre-value instead of definite: definite
	// recording incremented i at definition, so trap
	// propagation resolved ++i past the code element and
	// the copy was lost (round 21 P3).
	recordConditional := conditional
	if len(cmd) > 0 {
		switch filepath.Base(cmd[0]) {
		case "trap", "eval":
			recordConditional = true
		}
	}
	s.recordSegToks(seg.toks, vars, recordConditional, cmd)
	s.prevSeg = &seg
	return cmd
}

// captureCommand records one command segment's captures
// (for/set/read/printf/eval/...), shared by the direct segment
// path and the delayed producer-continuation readings.
func (s *captureState) captureCommand(cmd []string, idx int, seg segmentInfo, vars map[string][]string, ctx *checkCtx, conditional, coprocSeg bool) {
	if len(cmd) == 0 {
		return
	}
	ctx.funcs = s.funcs
	switch filepath.Base(cmd[0]) {
	case "for", "select":
		s.captureFor(cmd, vars, ctx, conditional)
	case "set":
		s.captureSet(cmd[1:], vars, ctx, conditional)
	case "shift":
		s.captureShift(cmd[1:], vars, ctx, conditional)
	case "read", "mapfile", "readarray":
		s.captureRead(idx, seg, cmd, vars, ctx, conditional)
	case "unset":
		s.captureUnset(cmd[1:], vars, conditional)
	case "printf":
		s.capturePrintfV(cmd[1:], vars, ctx, conditional)
	case "getopts":
		s.captureGetopts(seg, cmd[1:], vars, ctx, conditional)
	case "trap":
		s.captureTrap(cmd[1:], vars, ctx, conditional)
	case "let":
		for _, arg := range cmd[1:] {
			recordArithSideEffects(stripOuterQuotes(arg), vars, conditional)
		}
	case "eval":
		persistFuncs := !hasSep(seg.sepsBefore, "|") && !hasSep(seg.sepsAfter, "|") &&
			!hasSep(seg.sepsAfter, "&") && !coprocSeg
		for _, scope := range s.scopes {
			if scope.kind == "subshell" {
				persistFuncs = false
			}
		}
		s.captureEval(cmd[1:], vars, ctx, conditional, persistFuncs)
	}
}

// isCaptureCommand reports whether captureCommand records
// anything for this command word.
func isCaptureCommand(word string) bool {
	switch filepath.Base(word) {
	case "for", "select", "set", "shift", "read", "mapfile",
		"readarray", "unset", "printf", "getopts", "trap", "eval", "let":
		return true
	}
	return false
}

// producerContinuationSeg returns the segment after the
// producer substitution that starts after segment idx, when
// that segment continues the same command (no command
// separator before it), or -1.
func producerContinuationSeg(segs []segmentInfo, idx int) int {
	depth := 0
	for j := idx + 1; j < len(segs); j++ {
		for _, sep := range segs[j].sepsBefore {
			switch sep {
			case "(":
				depth++
			case ")":
				depth--
			}
		}
		if depth <= 0 {
			if hasSep(segs[j].sepsBefore, ";") ||
				hasSep(segs[j].sepsBefore, "&&") ||
				hasSep(segs[j].sepsBefore, "||") ||
				hasSep(segs[j].sepsBefore, "|") ||
				hasSep(segs[j].sepsBefore, "&") ||
				len(segs[j].toks) == 0 {
				return -1
			}
			return j
		}
	}
	return -1
}

// combineContinuationReadings extends command readings with
// continuation words: glued onto the last word, or as further
// words. Readings are deduped and bounded; past the bound the
// capture fails closed, like the other capture bounds.
func (s *captureState) combineContinuationReadings(readings [][]string, words []string) [][]string {
	out, overflow := combineContinuationReadings(readings, words)
	if overflow {
		s.evalOverflow = true // too many readings: fail closed
	}
	return out
}

func combineContinuationReadings(readings [][]string, words []string) ([][]string, bool) {
	if len(words) == 0 {
		return readings, false
	}
	var out [][]string
	seen := map[string]bool{}
	add := func(reading []string) {
		key := strings.Join(reading, "\x00")
		if seen[key] {
			return
		}
		seen[key] = true
		out = append(out, reading)
	}
	for _, reading := range readings {
		if len(reading) > 0 {
			glued := append([]string(nil), reading...)
			glued[len(glued)-1] += words[0]
			glued = append(glued, words[1:]...)
			add(glued)
		}
		add(append(append([]string(nil), reading...), words...))
	}
	if len(out) > maxUnionAlts {
		return out[:maxUnionAlts], true
	}
	return out, false
}

// foldProducerWord folds a word ending in a producer
// substitution (`"$`, `pre$`) to a synthetic reference holding
// the exact producer output, for function-call argument
// capture where the producer segments follow the call segment.
func foldProducerWord(word string, segs []segmentInfo, idx int, vars map[string][]string, ctx *checkCtx, depth int, seq *int) string {
	outputs, arithmetic := substProducerOutputs(segs, idx, vars, ctx, depth)
	if arithmetic {
		return word + "((0))"
	}
	if len(outputs) == 0 || vars == nil {
		return strings.TrimSuffix(word, "$") + unknownAlt
	}
	*seq++
	synthetic := "__orion_producer_call" + strconv.Itoa(*seq) +
		"_" + strconv.Itoa(len(vars))
	setVarAlts(vars, synthetic, expandedOutputAlts(outputs, vars, ctx))
	return strings.TrimSuffix(word, "$") + "${" + synthetic + "}"
}

// continuationArgReadings extends argument readings with the
// words after a producer substitution, glued and separate,
// recursing while the continuation itself ends in a producer
// (`f "$(echo /tmp)" " $HOME"`, round 12 P2). Past the reading
// bound the readings truncate; callers that must fail closed
// use the capture-state path instead.
func continuationArgReadings(segs []segmentInfo, idx int, base [][]string, vars map[string][]string, ctx *checkCtx, depth int, seq *int) [][]string {
	cont := producerContinuationSeg(segs, idx)
	if cont < 0 {
		return base
	}
	words := mergeGluedBacktickWords(segs[cont].toks)
	if len(words) == 0 {
		return base
	}
	endsProducer := strings.HasSuffix(words[len(words)-1], "$") &&
		!strings.HasSuffix(words[len(words)-1], "$$") &&
		!strings.HasSuffix(words[len(words)-1], `\$`) &&
		len(segs[cont].sepsAfter) > 0 && segs[cont].sepsAfter[0] == "("
	if endsProducer {
		words[len(words)-1] = foldProducerWord(words[len(words)-1],
			segs, cont, vars, ctx, depth, seq)
	}
	readings, _ := combineContinuationReadings(base, words)
	if endsProducer {
		return continuationArgReadings(segs, cont, readings, vars, ctx, depth, seq)
	}
	return readings
}

// captureCommandReadings captures every reading of a delayed
// command and unions the outcomes: each reading captures on a
// copy of the current variables, and a variable any reading
// changes unions its outcome in every reading (the current
// value where a reading leaves it, empty where a reading
// unsets it).
func (s *captureState) captureCommandReadings(pending *pendingCommand, readings [][]string, vars map[string][]string, ctx *checkCtx) {
	if len(readings) == 0 || len(readings[0]) == 0 ||
		!isCaptureCommand(readings[0][0]) {
		return
	}
	if ctx == nil {
		ctx = newCheckCtx()
	}
	snapshot := snapshotVars(vars)
	var outcomes []map[string][]string
	changed := map[string]bool{}
	for _, reading := range readings {
		copyVars := snapshotVars(snapshot)
		s.captureCommand(reading, pending.idx, pending.segInfo,
			copyVars, ctx, pending.conditional, pending.coproc)
		outcomes = append(outcomes, copyVars)
		keys := map[string]bool{}
		for k := range snapshot {
			keys[k] = true
		}
		for k := range copyVars {
			keys[k] = true
		}
		for k := range keys {
			before, beforeOK := snapshot[k]
			after, afterOK := copyVars[k]
			if beforeOK != afterOK ||
				strings.Join(altsOfTokens(before), "\x00") !=
					strings.Join(altsOfTokens(after), "\x00") {
				changed[k] = true
			}
		}
	}
	for k := range changed {
		var alts []string
		allDeleted := true
		for _, outcome := range outcomes {
			if v, ok := outcome[k]; ok {
				allDeleted = false
				alts = append(alts, altsOfTokens(v)...)
			} else {
				alts = append(alts, "")
			}
		}
		if allDeleted {
			delete(vars, k)
		} else {
			setVarAlts(vars, k, alts)
		}
	}
}

// gluedWordAlts returns the exact alternatives of one glued
// suffix word (backtick producer, quoted or literal component)
// expanded at assignment time, whitespace included.
func gluedWordAlts(word string, vars map[string][]string, ctx *checkCtx) []string {
	if strings.HasPrefix(word, "~") {
		// A tilde glued after a substitution is literal
		// text, not a home expansion.
		return []string{word}
	}
	return captureAltsUnsplit(stripSyntacticQuotes(word), vars, ctx)
}

// codeConcatAlts returns the quote-as-data alternatives of a
// glued concatenation that is assignment-shaped eval code: the
// pending alternative may be a synthetic producer reference, so
// it is expanded before the shape check (`c=$(echo 'x=')` +
// "`echo '\"/tmp $HOME\"'`" + ` concatenates to the code
// x="/tmp $HOME", round 12 P2).
func codeConcatAlts(alt string, rawTexts []string, vars map[string][]string, ctx *checkCtx) []string {
	var out []string
	// A glued suffix word may carry the retained closing
	// quote of a quoted first component at its start (and
	// the opening quote of a following component at its
	// end): `c="$(echo 'x=')"'"/tmp $HOME"'` reaches here
	// as the suffix word ""/tmp $HOME", and
	// `c=$(echo 'x=')'"'"/tmp $HOME"'"'` as ""/tmp $HOME"".
	// The quote-as-data candidate drops one such retained
	// quote at each end (round 13 P2); candidates are only
	// kept when the concatenation is assignment-shaped.
	var raws []string
	for _, raw := range rawTexts {
		raws = append(raws, raw)
		if strings.HasPrefix(raw, "\"") && len(raw) > 1 {
			raws = append(raws, raw[1:])
		}
		if strings.HasSuffix(raw, "\"") && len(raw) > 1 && !escapedAt(raw, len(raw)-1) {
			raws = append(raws, raw[:len(raw)-1])
		}
		if len(raw) > 2 && strings.HasPrefix(raw, "\"") &&
			strings.HasSuffix(raw, "\"") && !escapedAt(raw, len(raw)-1) {
			raws = append(raws, raw[1:len(raw)-1])
		}
	}
	for _, raw := range raws {
		if codeRawShape(alt + raw) {
			out = append(out, alt+raw)
		}
		for _, expanded := range captureAltsUnsplit(alt, vars, ctx) {
			if expanded == unknownAlt || expanded == overflowAlt {
				continue
			}
			if codeRawShape(expanded + raw) {
				out = append(out, expanded+raw)
			}
		}
	}
	return out
}

// bracedBaseInfo is the parsed base of a braced expansion:
// an identifier, positional (`1`, `10`) or special (`@`,
// `*`, `#`, `?`, `$`, `-`) parameter, optionally subscripted
// (`d[0]`, `m[k]`, `d[i]` with i statically known) and
// optionally indirect (`!n`, `!d[0]`, `!1`).
type bracedBaseInfo struct {
	name, key, tail string
	indirect        bool
	hasSubscript    bool
	wholeArray      bool // subscript is @ or *
	// base is the raw recorded texts the expansion's base
	// value can take: for an indirect base, the texts of
	// the variable the recorded name alternatives point at
	// (the target may itself be an element, `n='d[0]'`).
	base []string
	// holder is the recorded name alternatives of an
	// indirect base (nil when unrecorded).
	holder []string
	// keys are the recorded variable keys an assign
	// operator through this base writes: the element/
	// identifier key itself, or an indirect base's target
	// identifier keys (bash assigns through an indirect
	// name, round 19 P2).
	keys []string
	// keysExact reports whether keys are the definite
	// assign targets, rather than every element an
	// unresolved subscript can hit.
	keysExact bool
	// assignable reports whether an assign operator
	// (`:=`/`=`) through this base can take its word: a
	// plain identifier/element, or an indirect base whose
	// recorded name can be a plain identifier (an element
	// or positional target name, an empty name, and a
	// positional/special base cannot be assigned).
	assignable bool
	// emptyKeys is the `${!d[@]:-word}` form on a known
	// empty array: the keys expansion is empty, so a
	// default word is taken but an alternate/assign word
	// is not (round 19 P3).
	emptyKeys bool
	ok        bool
}

// scanSubscript returns the subscript text of a leading
// `[...]` in tail and the remainder, honouring nested
// brackets, nested ${...} and quotes (`d[a[0]]`,
// `d[${i}]`).
func scanSubscript(tail string) (sub, rest string, ok bool) {
	depth := 0
	var quote byte
	for i := 0; i < len(tail); i++ {
		c := tail[i]
		if quote == '\'' {
			if c == '\'' {
				quote = 0
			}
			continue
		}
		if c == '\\' && i+1 < len(tail) {
			i++
			continue
		}
		if quote == '"' {
			if c == '"' {
				quote = 0
			}
			continue
		}
		switch {
		case c == '\'' || c == '"':
			quote = c
		case c == '$' && i+1 < len(tail) && tail[i+1] == '{':
			if _, w, found := scanBraced(tail[i:]); found {
				i += w - 1
			}
		case c == '[':
			depth++
		case c == ']':
			depth--
			if depth == 0 {
				return tail[1:i], tail[i+1:], true
			}
		}
	}
	return "", "", false
}

// followExactRefAlts follows exact-reference alternatives
// (`$c`, `${d[0]}`: a nameref or alias copy) to the recorded
// texts they name, bounded so a reference cycle terminates.
// A reference to an array name in scalar context is its
// first element (`declare -n r=d; e="$r"` is `d[0]`).
func followExactRefAlts(alts []string, vars map[string][]string) []string {
	return followExactRefAltsDepth(alts, vars, 0)
}

func followExactRefAltsDepth(alts []string, vars map[string][]string, depth int) []string {
	values := alts
	for iter := 0; iter < 16; iter++ {
		var next []string
		followed := false
		for _, v := range values {
			target, exact := exactVarRef(v)
			if exact {
				if talts, found := rawAlternatives(vars, target); found {
					if !strings.Contains(target, "[") {
						if elem, found := rawAlternatives(vars, target+"[0]"); found &&
							len(arrayAllElementKeys(vars, target)) > 0 {
							talts = elem
						}
					}
					next = append(next, talts...)
					followed = true
					continue
				}
				if strings.Contains(target, "[") && depth < 16 {
					// An element reference whose
					// subscript is an expression
					// (`declare -n r='d[i]'` with i
					// recorded) resolves against
					// the element it names.
					base, tail := splitVarName(target)
					if sub, rest, ok := scanSubscript(tail); ok && rest == "" {
						if talts, _, _ := resolveElementAlts(base, sub, vars, depth+1); talts != nil {
							next = append(next, talts...)
							followed = true
							continue
						}
					}
				}
			}
			next = append(next, v)
		}
		values = dedupeAlts(next)
		if !followed || len(values) > maxUnionAlts {
			break
		}
	}
	return values
}

// emptyArrayState reports whether name is a known empty
// array (definite) or possibly empty (a conditional empty
// assignment unioned with elements).
func emptyArrayState(name string, vars map[string][]string) (definite, possible bool) {
	marker, recorded := rawAlternatives(vars, emptyArrayMarker(name))
	if !recorded {
		return false, false
	}
	definite = true
	for _, alt := range marker {
		if alt == "1" {
			possible = true
		} else {
			definite = false
		}
	}
	return definite && possible, possible && !definite
}

// resolveElementAlts returns the raw recorded texts a
// subscripted element `name[sub]` can take and the element
// keys it can name. A statically-known subscript expression
// is evaluated (`d[i]`/`d[$i]`/`d[1+0]`/`d[-1]` with i
// recorded, `m[$k]` with k recorded, round 19 P2); a
// subscript that cannot be resolved unions every recorded
// element, like the generic expansion's computed subscript.
// A nameref name resolves against its target array
// (`declare -n r=d; ${r[0]}`).
func resolveElementAlts(name, sub string, vars map[string][]string, depth int) (alts []string, keys []string, exact bool) {
	trimmed := strings.TrimSpace(sub)
	if kalts, found := rawAlternatives(vars, name+"["+sub+"]"); found {
		return followExactRefAltsDepth(kalts, vars, depth), []string{name + "[" + sub + "]"}, true
	}
	elemKeys := arrayAllElementKeys(vars, name)
	assoc, indexed := false, false
	for _, key := range elemKeys {
		inner := key[len(name)+1 : len(key)-1]
		if _, err := strconv.Atoi(inner); err != nil {
			assoc = true
		} else {
			indexed = true
		}
	}
	assoc = assoc && !indexed
	unionAll := func() ([]string, []string, bool) {
		var out []string
		for _, key := range elemKeys {
			kalts, _ := rawAlternatives(vars, key)
			out = append(out, kalts...)
		}
		if len(elemKeys) == 0 {
			if nameAlts, recorded := rawAlternatives(vars, name); recorded {
				out = append(out, nameAlts...)
			}
		}
		return followExactRefAltsDepth(dedupeAlts(out), vars, depth), elemKeys, false
	}
	if assoc {
		// An associative subscript is a string: a bare
		// word is the literal key, a $ reference expands
		// (`m[$k]` with k=k, round 19 P2).
		if !strings.Contains(sub, "$") {
			key := name + "[" + stripSyntacticQuotes(trimmed) + "]"
			if kalts, found := rawAlternatives(vars, key); found {
				return followExactRefAltsDepth(kalts, vars, depth), []string{key}, true
			}
			return []string{""}, []string{key}, true
		}
		res := expandParamVariants(trimmed, vars, "", "")
		if res.unknown() || res.failClosed || len(res.variants) == 0 {
			return unionAll()
		}
		var out []string
		for _, v := range res.variants {
			key := name + "[" + stripQuoteMarkers(v.text) + "]"
			keys = append(keys, key)
			if kalts, found := rawAlternatives(vars, key); found {
				out = append(out, kalts...)
			} else {
				out = append(out, "")
			}
		}
		return followExactRefAltsDepth(dedupeAlts(out), vars, depth), dedupeAlts(keys), true
	}
	if len(elemKeys) == 0 && depth < 16 {
		// A nameref name (`declare -n r=d`, `r='d[0]'`)
		// has no element keys of its own; resolve the
		// subscript against its target, negative indices
		// included (`${r[-1]}`).
		if nameAlts, recorded := rawAlternatives(vars, name); recorded && len(nameAlts) > 0 {
			allExact := true
			for _, alt := range nameAlts {
				if _, exact := exactVarRef(alt); !exact {
					allExact = false
				}
			}
			if allExact {
				var out []string
				var outKeys []string
				followed := false
				for _, alt := range nameAlts {
					target, _ := exactVarRef(alt)
					if target == name {
						continue
					}
					if strings.Contains(target, "[") {
						base, tail := splitVarName(target)
						sub2, rest, ok := scanSubscript(tail)
						if !ok || rest != "" {
							continue
						}
						talts, tkeys, _ := resolveElementAlts(base, sub2, vars, depth+1)
						if indices, resolved := arithAlternatives(trimmed, vars); resolved {
							for _, idx := range indices {
								if idx == 0 || idx == -1 {
									out = append(out, talts...)
								} else {
									out = append(out, "")
								}
							}
						} else {
							out = append(out, talts...)
						}
						outKeys = append(outKeys, tkeys...)
						followed = true
						continue
					}
					talts, tkeys, _ := resolveElementAlts(target, sub, vars, depth+1)
					out = append(out, talts...)
					outKeys = append(outKeys, tkeys...)
					followed = true
				}
				if followed {
					return followExactRefAltsDepth(dedupeAlts(out), vars, depth), dedupeAlts(outKeys), true
				}
			}
		}
	}
	indices, resolved := arithAlternatives(trimmed, vars)
	if !resolved {
		// A nameref name (`declare -n r=d`) has no element
		// keys of its own; resolve against the target.
		if depth < 16 && len(elemKeys) == 0 {
			if nameAlts, recorded := rawAlternatives(vars, name); recorded {
				var out []string
				var outKeys []string
				followed := false
				for _, alt := range nameAlts {
					target, exact := exactVarRef(alt)
					if !exact {
						continue
					}
					if strings.Contains(target, "[") {
						// Nameref to an element: a
						// scalar, so [0] is the
						// element itself.
						if trimmed == "0" {
							if talts, found := rawAlternatives(vars, target); found {
								out = append(out, talts...)
								outKeys = append(outKeys, target)
								followed = true
							}
						}
						continue
					}
					talts, tkeys, _ := resolveElementAlts(target, sub, vars, depth+1)
					out = append(out, talts...)
					outKeys = append(outKeys, tkeys...)
					followed = true
				}
				if followed {
					return followExactRefAltsDepth(dedupeAlts(out), vars, depth), dedupeAlts(outKeys), false
				}
			}
		}
		return unionAll()
	}
	maxIndex := -1
	for _, key := range elemKeys {
		if n, err := strconv.Atoi(key[len(name)+1 : len(key)-1]); err == nil && n > maxIndex {
			maxIndex = n
		}
	}
	var out []string
	for _, idx := range indices {
		if idx < 0 {
			// A negative subscript counts back from
			// past the largest index (`d[-1]`).
			if maxIndex < 0 {
				out = append(out, "")
				continue
			}
			idx = maxIndex + 1 + idx
			if idx < 0 {
				out = append(out, "")
				continue
			}
		}
		key := name + "[" + strconv.Itoa(idx) + "]"
		keys = append(keys, key)
		if kalts, found := rawAlternatives(vars, key); found {
			out = append(out, kalts...)
		} else if len(elemKeys) > 0 {
			out = append(out, "")
		} else if nameAlts, recorded := rawAlternatives(vars, name); recorded {
			// A scalar's [0] is the scalar itself; a
			// nameref name resolves against its target
			// array's element.
			if depth < 16 {
				followed := false
				for _, alt := range nameAlts {
					target, exact := exactVarRef(alt)
					if !exact {
						continue
					}
					if strings.Contains(target, "[") {
						if idx == 0 {
							if talts, found := rawAlternatives(vars, target); found {
								out = append(out, talts...)
								keys = append(keys, target)
								followed = true
							}
						} else {
							out = append(out, "")
							followed = true
						}
						continue
					}
					talts, tkeys, _ := resolveElementAlts(target, sub, vars, depth+1)
					out = append(out, talts...)
					keys = append(keys, tkeys...)
					followed = true
				}
				if followed {
					continue
				}
			}
			if idx == 0 {
				out = append(out, nameAlts...)
			} else {
				out = append(out, "")
			}
		}
	}
	return followExactRefAltsDepth(dedupeAlts(out), vars, depth), dedupeAlts(keys), true
}

// bracedBase parses the base of a braced expansion and
// returns its raw recorded texts (see bracedBaseInfo).
// ok=false for other shapes (`${!d[@]}` with no operator
// tail is the array-keys expansion, not indirect; with an
// operator tail on a known multi-element array it is an
// invalid indirect expansion).
func bracedBase(content string, vars map[string][]string) bracedBaseInfo {
	rest := content
	indirect := false
	if strings.HasPrefix(rest, "!") {
		indirect = true
		rest = rest[1:]
	}
	name, tail := splitVarName(rest)
	if name == "" {
		return bracedBaseInfo{}
	}
	ident := isVarStart(name[0])
	positional := name[0] >= '0' && name[0] <= '9'
	special := len(name) == 1 && strings.ContainsRune("@*#?$-", rune(name[0]))
	if !ident && !positional && !special {
		return bracedBaseInfo{}
	}
	if indirect && special {
		return bracedBaseInfo{}
	}
	info := bracedBaseInfo{name: name, key: name, indirect: indirect, ok: true}
	var holder []string
	holderRecorded := false
	if strings.HasPrefix(tail, "[") {
		if !ident {
			return bracedBaseInfo{}
		}
		sub, restTail, found := scanSubscript(tail)
		if !found {
			return bracedBaseInfo{}
		}
		info.hasSubscript = true
		info.tail = restTail
		if sub == "@" || sub == "*" {
			info.wholeArray = true
			if !indirect {
				holder, holderRecorded = rawAlternatives(vars, name)
				info.keys = []string{name}
			} else {
				// `${!d[@]}` is the array-keys expansion;
				// with an operator tail it is indirect
				// through the joined element value as a
				// name, which is only a valid name for an
				// empty array (default word taken) or a
				// single element (round 19 P3).
				if info.tail == "" {
					return bracedBaseInfo{}
				}
				elemKeys := arrayAllElementKeys(vars, name)
				emptyDefinite, emptyPossible := emptyArrayState(name, vars)
				switch {
				case emptyDefinite:
					info.emptyKeys = true
					return info
				case len(elemKeys) == 1:
					holder, holderRecorded = rawAlternatives(vars, elemKeys[0])
				case len(elemKeys) > 1 && !emptyPossible:
					return bracedBaseInfo{}
				case len(elemKeys) > 1:
					info.emptyKeys = true
					return info
				default:
					holder, holderRecorded = rawAlternatives(vars, name)
				}
			}
		} else {
			info.key = name + "[" + sub + "]"
			holder, info.keys, info.keysExact = resolveElementAlts(name, sub, vars, 0)
			holderRecorded = holder != nil
		}
	} else {
		info.tail = tail
		holder, holderRecorded = rawAlternatives(vars, name)
		if ident {
			info.keys = []string{name}
			info.keysExact = true
		}
	}
	if !indirect {
		if holderRecorded {
			info.base = followExactRefAlts(holder, vars)
		}
		info.assignable = ident
		return info
	}
	// A producer-captured name (`n=$(echo u)`) is stored
	// as a synthetic producer reference, and a name copied
	// from an element (`n=${d[0]}`) as an element
	// reference: resolve those to the name texts they hold
	// before the indirect lookup.
	if holderRecorded {
		var resolved []string
		for _, alt := range holder {
			if target, exact := exactVarRef(alt); exact &&
				(strings.HasPrefix(target, "__orion_producer") ||
					strings.Contains(target, "[")) {
				resolved = append(resolved, followExactRefAlts([]string{alt}, vars)...)
				continue
			}
			resolved = append(resolved, alt)
		}
		holder = dedupeAlts(resolved)
	}
	info.holder = holder
	if !holderRecorded {
		// The indirect name is unrecorded: it can be a
		// plain identifier, so an assign operator can
		// take its word.
		info.assignable = true
		return info
	}
	var base []string
	for _, alt := range holder {
		target := stripOuterQuotes(strings.TrimSpace(alt))
		if target == unknownAlt || target == overflowAlt {
			info.assignable = true
			continue
		}
		tname, ttail := splitVarName(target)
		if tname == "" || (!isVarStart(tname[0]) &&
			!(tname[0] >= '0' && tname[0] <= '9')) {
			continue
		}
		tkey := tname
		if strings.HasPrefix(ttail, "[") && strings.HasSuffix(ttail, "]") {
			sub := ttail[1 : len(ttail)-1]
			if sub != "@" && sub != "*" {
				tkey = tname + "[" + sub + "]"
			}
			ttail = ""
		}
		if ttail != "" {
			continue
		}
		// Bash assigns through an indirect plain
		// identifier name (`n=u; ${!n:=$c}` sets u);
		// an element/positional target name cannot be
		// assigned (round 19 P2).
		if isVarName(target) {
			info.assignable = true
			info.keys = append(info.keys, target)
		}
		if talts, found := rawAlternatives(vars, tkey); found {
			base = append(base, talts...)
		}
	}
	info.keys = dedupeAlts(info.keys)
	info.keysExact = len(info.keys) > 0
	info.base = followExactRefAlts(dedupeAlts(base), vars)
	return info
}

// bracedRawValues returns the raw recorded texts a braced
// operator-word, indirect or plain-element expansion can
// produce (`${u:-$c}`, `${u-$c}`, `${u:=$c}`, `${c:+$c}`,
// `${!n}` with n naming a recorded variable, round 17 P2;
// the operator word's left-hand side may also be a
// positional/special parameter, `${1:-$c}`, `${@:-$c}`, and
// the indirect name an array element or positional,
// `${!d[0]}`, `${!1}`, round 18 P2; the subscript may be a
// statically-known expression, `${!d[i]}`, `${d[i]}`, and
// an assign operator assigns through an indirect base,
// `${!n:=$c}`, round 19 P2), or handled=false for other
// braced forms, which keep their existing handling. The
// operator word's own raw texts are possible results of
// the default/assign/alternate operators; the base value's
// raw texts are possible results of the
// default/assign/error operators. An indirect expansion
// resolves through the recorded name alternatives to the
// target's raw texts. The always-non-empty specials
// (`#`, `?`, `$`, `-`, `0`) never take a default word, and
// a positional/special base cannot be assigned
// (`${1:=$c}` is a shell error), so those operator forms
// keep their existing handling instead of gaining a
// branch-union false positive.
func bracedRawValues(content string, vars map[string][]string, expand func(string) []string) ([]string, bool) {
	info := bracedBase(content, vars)
	if !info.ok {
		return nil, false
	}
	if info.tail == "" {
		if info.indirect || info.hasSubscript && !info.wholeArray {
			return info.base, true
		}
		return nil, false
	}
	alwaysNonEmpty := !info.indirect && (info.name == "0" ||
		(len(info.name) == 1 && strings.ContainsRune("#?$-", rune(info.name[0]))))
	for _, op := range []string{":-", ":=", ":+", ":?", "-", "=", "+", "?"} {
		if !strings.HasPrefix(info.tail, op) {
			continue
		}
		word := info.tail[len(op):]
		var out []string
		switch op {
		case ":-", "-":
			if alwaysNonEmpty {
				return nil, false
			}
			out = append(out, info.base...)
			out = append(out, expand(word)...)
		case ":=", "=":
			if !info.assignable {
				if info.indirect {
					// The assign word is not taken
					// (empty/invalid indirect name);
					// the base value is the result.
					return dedupeAlts(append([]string(nil), info.base...)), true
				}
				return nil, false
			}
			out = append(out, info.base...)
			out = append(out, expand(word)...)
		case ":+", "+":
			out = append(out, "")
			if !info.emptyKeys {
				out = append(out, expand(word)...)
			}
		case ":?", "?":
			out = append(out, info.base...)
		}
		return dedupeAlts(out), true
	}
	return nil, false
}

// rawWordTexts returns the raw texts one word can contribute
// to a concatenation before expansion: producer spans become
// their raw output texts, recorded variable references their
// raw alternatives, and everything else (quotes included)
// stays literal, so a quote that was data in eval code being
// built by concatenation survives (`'"/tmp $HOME"'` glued
// after a producer's `x=`, round 14 P2). An unrecorded
// variable stays as its literal reference, for the inner
// capture to resolve. Nil when a producer is unknown or the
// alternatives overflow the union bound.
func rawWordTexts(word string, vars map[string][]string, ctx *checkCtx) []string {
	if ctx == nil {
		ctx = newCheckCtx()
	}
	if hasArithSideEffectPattern(word) {
		// Sequential expansion on a clone: a later
		// expansion in the word sees an earlier one's
		// increment, without leaking into the caller.
		vars = snapshotVars(vars)
	}
	var expand func(s string) []string
	expand = func(s string) []string {
		// Earliest producer or variable reference.
		idx, width := -1, 0
		var values []string
		sideContent, sideExpr := "", ""
		for i := 0; i < len(s); i++ {
			if s[i] == '\\' && i+1 < len(s) {
				i++
				continue
			}
			if s[i] == '`' {
				end := -1
				for j := i + 1; j < len(s); j++ {
					if s[j] == '`' && !escapedAt(s, j) {
						end = j
						break
					}
				}
				if end < 0 {
					return []string{s}
				}
				if ctx.substDepth >= maxSubstDepth {
					return nil
				}
				ctx.substDepth++
				outputs := producerOutputsForSegments(
					splitSegmentInfos(tokenize(s[i+1:end])), vars, ctx, 0)
				if protected := protectBackslashes(s[i+1 : end]); protected != s[i+1:end] {
					outputs = append(outputs, producerOutputsForSegments(
						splitSegmentInfos(tokenize(protected)), vars, ctx, 0)...)
				}
				ctx.substDepth--
				values = producerRawTexts(outputs)
				idx, width = i, end+1-i
				break
			}
			if s[i] == '$' && i+2 < len(s) && s[i+1] == '(' && s[i+2] == '(' {
				w := scanParenGroup(s[i:])
				if w <= 0 || i+w > len(s) {
					return []string{s}
				}
				values = []string{s[i : i+w]}
				if w >= 5 {
					sideExpr = s[i+3 : i+w-2]
				}
				idx, width = i, w
				break
			}
			if s[i] == '$' && i+1 < len(s) && s[i+1] == '(' &&
				!(i+2 < len(s) && s[i+2] == '(') {
				w := scanParenGroup(s[i:])
				if w <= 0 || i+w > len(s) {
					return []string{s}
				}
				if ctx.substDepth >= maxSubstDepth {
					return nil
				}
				ctx.substDepth++
				outputs := producerOutputsForSegments(
					splitSegmentInfos(tokenize(s[i+2:i+w-1])), vars, ctx, 0)
				ctx.substDepth--
				values = producerRawTexts(outputs)
				idx, width = i, w
				break
			}
			if s[i] == '$' && i+1 < len(s) && s[i+1] == '{' {
				// Operator-word and indirect copies
				// (`${u:-$c}`, `${c:+$c}`, `${!n}` where
				// n=c and c holds eval code, round 17
				// P2): the result is the raw text of the
				// operator word, the base value, or the
				// indirect target, exactly as a plain
				// copy substitutes the recorded text.
				// Expanding generically strips the data
				// quotes and the code is lost.
				if content, w, ok := scanBraced(s[i:]); ok {
					if vals, handled := bracedRawValues(content, vars, expand); handled {
						if len(vals) == 0 {
							// An indirect base naming
							// an unrecorded variable:
							// empty is one possible
							// value, and keeping it
							// lets a later expansion
							// in the word expand too
							// (`${!d[i++]}${!d[i]}`).
							vals = []string{""}
						}
						values = vals
						sideContent = content
						idx, width = i, w
						break
					}
				}
			}
			if s[i] == '$' {
				loc := evalVarRe.FindStringSubmatchIndex(s[i:])
				if loc != nil && loc[0] == 0 {
					name := ""
					if loc[2] >= 0 {
						name = s[i+loc[2] : i+loc[3]]
					} else {
						name = s[i+loc[4] : i+loc[5]]
					}
					if alts, recorded := rawAlternatives(vars, evalRefKey(name)); recorded {
						// Follow exact-reference
						// alternatives (a nameref or
						// alias copy, `declare -n
						// r=c; eval "$r"`, round 16
						// P2) to the recorded value
						// they name, bounded so a
						// reference cycle terminates.
						values = alts
						for depth := 0; depth < 16; depth++ {
							var next []string
							followed := false
							for _, v := range values {
								if target, exact := exactVarRef(v); exact {
									if talts, ok := rawAlternatives(vars, target); ok {
										next = append(next, talts...)
										followed = true
										continue
									}
									if strings.Contains(target, "[") {
										base, tail := splitVarName(target)
										if sub, rest, ok := scanSubscript(tail); ok && rest == "" {
											if talts, _, _ := resolveElementAlts(base, sub, vars, 0); talts != nil {
												next = append(next, talts...)
												followed = true
												continue
											}
										}
									}
								}
								next = append(next, v)
							}
							values = dedupeAlts(next)
							if !followed || len(values) > maxUnionAlts {
								break
							}
						}
						idx, width = i, loc[1]
						break
					}
					// Unrecorded: keep the literal
					// reference and scan past it.
					i += loc[1] - 1
					continue
				}
			}
		}
		if idx < 0 {
			return []string{s}
		}
		if len(values) == 0 {
			return nil
		}
		if sideContent != "" {
			applyBracedArithSideEffects(sideContent, vars, true)
			recordTokArithSideEffects(sideContent, vars, true)
		}
		if sideExpr != "" {
			recordArithSideEffects(sideExpr, vars, true)
		}
		suffixes := expand(s[idx+width:])
		if suffixes == nil {
			return nil
		}
		var out []string
		for _, v := range values {
			if v == unknownAlt || v == overflowAlt {
				continue
			}
			for _, suffix := range suffixes {
				out = append(out, s[:idx]+v+suffix)
				if len(out) > maxUnionAlts {
					return nil
				}
			}
		}
		return out
	}
	return expand(word)
}

// codeQuoteVariants returns the quote-as-data readings of a
// concatenated eval-code candidate: the tokenizer cannot tell
// a retained syntactic quote (the closing quote of a quoted
// producer component, an empty `""` component) from a quote
// that was single-quoted data, so dropping a retained quote
// at either end and collapsing an empty-quote pair are
// further readings, kept only when assignment-shaped by the
// caller (`"x=""/tmp $HOME"` reads as `x="/tmp $HOME"`,
// round 14 P2).
func codeQuoteVariants(s string) []string {
	seen := map[string]bool{s: true}
	out := []string{s}
	for i := 0; i < len(out) && len(out) <= 16; i++ {
		cur := out[i]
		var cands []string
		if strings.HasPrefix(cur, "\"") && len(cur) > 1 {
			cands = append(cands, cur[1:])
		}
		if strings.HasSuffix(cur, "\"") && len(cur) > 1 &&
			!escapedAt(cur, len(cur)-1) {
			cands = append(cands, cur[:len(cur)-1])
		}
		if strings.Contains(cur, `""`) {
			cands = append(cands,
				strings.ReplaceAll(cur, `""`, `"`),
				strings.ReplaceAll(cur, `""`, ``))
		}
		for _, cand := range cands {
			if !seen[cand] {
				seen[cand] = true
				out = append(out, cand)
			}
		}
	}
	return out
}

// codeRawAlts returns the assignment-shaped quote-as-data
// alternatives of a raw concatenated candidate.
func codeRawAlts(candidate string) []string {
	var out []string
	for _, variant := range codeQuoteVariants(candidate) {
		if codeRawShape(variant) {
			out = append(out, variant)
		}
	}
	return out
}

// hasRecordedRef reports whether word references a variable
// with a recorded value, so copying it can carry eval code or
// a protected joined value (round 16 P2).
func hasRecordedRef(word string, vars map[string][]string) bool {
	for _, m := range evalVarRe.FindAllStringSubmatch(word, -1) {
		name := m[1]
		if name == "" {
			name = m[2]
		}
		if _, recorded := rawAlternatives(vars, evalRefKey(name)); recorded {
			return true
		}
	}
	// Operator forms (`${c:-}`, `${c:0}`) name the variable
	// before the operator tail.
	for i := 0; i+1 < len(word); i++ {
		if word[i] != '$' || word[i+1] != '{' || escapedAt(word, i) {
			continue
		}
		content, width, ok := scanBraced(word[i:])
		if !ok {
			continue
		}
		// Recorded when the braced base (identifier,
		// positional, element, or indirect through any of
		// those, round 18 P2; a subscript-expression
		// element, round 19 P2) resolves to recorded
		// texts, or its recorded indirect name / known
		// empty keys expansion can carry an operator word.
		if info := bracedBase(content, vars); info.ok &&
			(len(info.base) > 0 || len(info.holder) > 0 || info.emptyKeys) {
			return true
		}
		_ = width
	}
	return false
}

// codeCopyAlts returns the quote-as-data eval-code readings a
// word copying a recorded value can carry (`"$c"`, `$c`,
// `"${d[0]}"`, `"$1"` where the source holds
// `x="/tmp $HOME"`): the raw recorded texts substituted into
// the word, kept when assignment-shaped, exactly as the
// direct assignment captured them. Expanding the reference
// alone strips the data quotes and the code is lost at the
// copy (round 16 P2).
func codeCopyAlts(word string, vars map[string][]string, ctx *checkCtx) []string {
	if !strings.Contains(word, "$") || !hasRecordedRef(word, vars) {
		return nil
	}
	var out []string
	for _, raw := range rawWordTexts(word, vars, ctx) {
		out = append(out, codeRawAlts(raw)...)
		// A producer-captured code alternative is stored
		// escaped (`x=\"/tmp \$HOME\"` from
		// `e=$(echo "$c")`): one unescaping level
		// recovers the code text.
		if unescaped := unescapeEvalDoubleQuoted(raw); unescaped != raw {
			out = append(out, codeRawAlts(unescaped)...)
		}
	}
	out = append(out, operatorCopyAlts(word, vars, ctx)...)
	return dedupeAlts(out)
}

// lengthRefTail substitutes a length reference in an
// operator tail (`${#c}` in `:0:${#c}`) with the code
// text's own length when the referenced value can be that
// text (same recorded alternative length): the base itself
// (`${c:0:${#c}}`, `${d[i]:0:${#d[i]}}`) or the indirect
// target holding it (`${!d[0]:0:${#c}}`, round 19 P3). A
// length reference to a shorter recorded value is left
// alone, so a truncating substring stays truncating.
func lengthRefTail(info bracedBaseInfo, alt string, vars map[string][]string) string {
	tail := info.tail
	altLen := len([]rune(alt))
	var b strings.Builder
	for i := 0; i < len(tail); i++ {
		if tail[i] == '$' && i+1 < len(tail) && tail[i+1] == '{' && !escapedAt(tail, i) {
			if content, width, ok := scanBraced(tail[i:]); ok &&
				strings.HasPrefix(content, "#") && len(content) > 1 {
				ref := content[1:]
				replace := !info.indirect && (ref == info.key || ref == info.name)
				if !replace {
					if refInfo := bracedBase(ref, vars); refInfo.ok &&
						!refInfo.wholeArray && !refInfo.indirect {
						for _, refAlt := range refInfo.base {
							if len([]rune(refAlt)) == altLen {
								replace = true
							}
						}
					}
				}
				if replace {
					b.WriteString(strconv.Itoa(altLen))
					i += width - 1
					continue
				}
			}
		}
		b.WriteByte(tail[i])
	}
	return b.String()
}

// operatorCopyAlts returns the eval-code readings of an
// operator-form copy (`e="${c:-}"`, `e="${c:0}"`,
// `e="${c#}"`, `e="${c/x/x}"` where c holds
// `x="/tmp $HOME"`, round 16 P2): the operator applies to
// the literal code text, through a synthetic variable
// holding it escaped, so a transforming operator
// (substitution, case) transforms the code exactly and an
// identity operator preserves it. Expanding the reference
// generically strips the data quotes first and the code is
// lost, as with the plain copy.
func operatorCopyAlts(word string, vars map[string][]string, ctx *checkCtx) []string {
	var out []string
	for i := 0; i+1 < len(word); i++ {
		if word[i] != '$' || word[i+1] != '{' || escapedAt(word, i) {
			continue
		}
		content, width, ok := scanBraced(word[i:])
		if !ok {
			continue
		}
		// The base may be a positional parameter or an
		// indirect element/positional name holding the
		// code (`${1:0}`, `${!d[0]:0}`, round 18 P2;
		// a subscript-expression element `${d[i]:0}`,
		// round 19 P2), not only an identifier.
		info := bracedBase(content, vars)
		if !info.ok || info.tail == "" {
			continue // plain copy: rawWordTexts covers it
		}
		if len(info.base) == 0 {
			continue
		}
		for _, alt := range info.base {
			if !codeRawShape(alt) {
				continue
			}
			varsCopy := make(map[string][]string, len(vars)+1)
			for k, v := range vars {
				varsCopy[k] = v
			}
			varsCopy["__orion_elem"] = []string{escapeLiteralAlt(alt)}
			// A length reference to the copied value
			// (`${c:0:${#c}}`, round 17 P2; through an
			// indirect/element base `${!d[0]:0:${#c}}`,
			// round 19 P3) is the code text's own
			// length; expanding it against every
			// recorded alternative of c (code and
			// expanded readings, different lengths)
			// failed the arithmetic and lost the copy.
			tailForAlt := lengthRefTail(info, alt, vars)
			res := expandParamVariants("${__orion_elem"+tailForAlt+"}", varsCopy, "", "")
			for _, v := range res.variants {
				candidate := word[:i] + v.text + word[i+width:]
				out = append(out, codeRawAlts(candidate)...)
			}
		}
		i += width - 1
	}
	return out
}

// markedCopyAlts returns the split-protected readings a word
// copying a recorded slash-joined value can carry: the raw
// recorded text with its quote markers, outer syntactic
// quotes dropped, so a later trim/substring use still sees
// the joined value whole (round 16 P2, see joinedArrayAlts).
func markedCopyAlts(word string, vars map[string][]string, ctx *checkCtx) []string {
	if !strings.Contains(word, "$") || !hasRecordedRef(word, vars) {
		return nil
	}
	var out []string
	for _, raw := range rawWordTexts(word, vars, ctx) {
		if strings.Contains(raw, quoteMarkStart) {
			out = append(out, stripOuterQuotes(raw))
		}
	}
	return out
}

// joinedWordAlts returns the scalar joined readings of a word
// or line holding one whole-array expansion (`"${a[*]}"`,
// `"${a[@]}"`, `"${a[@]:0}"` in a herestring or producer
// line): the expansion replaced by its joined alternatives,
// prefix and suffix kept. Expanding the word generically
// unions the elements instead, so `read b <<< "${a[*]}"`
// captured each element as a possible b and the joined line
// a re-split indexes was lost (round 16 P2). The assignment
// form already materializes the join (joinValueAlts); this
// is the same reading for read/producer lines.
func joinedWordAlts(text string, vars map[string][]string, ctx *checkCtx) []string {
	start, end, name, star, tail, ok := parseWholeArrayExpansion(text)
	if !ok {
		return nil
	}
	var out []string
	for _, joined := range joinedArrayAlts(name, star, tail, vars, ctx) {
		if joined == unknownAlt || joined == overflowAlt {
			continue
		}
		out = append(out, text[:start]+joined+text[end:])
	}
	return out
}

// producerRawTexts returns producer output texts with trailing
// newlines stripped (command substitution semantics), for the
// quote-as-data reading of concatenated eval code.
func producerRawTexts(outputs []producerOutput) []string {
	var texts []string
	for _, out := range outputs {
		if out.text == unknownAlt || out.text == overflowAlt {
			continue
		}
		texts = append(texts, strings.TrimRight(out.text, "\n"))
	}
	return texts
}

// backtickProducerTexts returns the raw output texts of the
// first backtick producer in a glued word, for the
// quote-as-data reading of concatenated eval code.
func backtickProducerTexts(word string, vars map[string][]string, ctx *checkCtx) []string {
	if ctx != nil && ctx.substDepth >= maxSubstDepth {
		return nil
	}
	open := -1
	for i := 0; i < len(word); i++ {
		if word[i] == '`' && !escapedAt(word, i) {
			open = i
			break
		}
	}
	if open < 0 {
		return nil
	}
	for i := open + 1; i < len(word); i++ {
		if word[i] == '`' && !escapedAt(word, i) {
			outputs := producerOutputsForSegments(
				splitSegmentInfos(tokenize(word[open+1:i])), vars, ctx, 0)
			return producerRawTexts(outputs)
		}
	}
	return nil
}

// escapedAt reports whether s[i] is backslash-escaped.
func escapedAt(s string, i int) bool {
	n := 0
	for j := i - 1; j >= 0 && s[j] == '\\'; j-- {
		n++
	}
	return n%2 == 1
}

// mergeGluedBacktickWords merges tokens split at spaces inside
// backtick substitutions back into whole words, including a
// glued sequence of backtick/literal components
// (`x=`echo /tmp“echo " $HOME"“ is three tokens, one word;
// round 12 P2). A word ends when its cumulative unescaped
// backtick count is even; an unmatched backtick (single-quoted
// literal text) leaves the tokens as they are.
func mergeGluedBacktickWords(toks []string) []string {
	var out []string
	for i := 0; i < len(toks); {
		if !strings.Contains(toks[i], "`") {
			out = append(out, toks[i])
			i++
			continue
		}
		total, j := 0, i
		for j < len(toks) && (total == 0 || total%2 == 1) {
			for k := 0; k < len(toks[j]); k++ {
				if toks[j][k] == '`' && !escapedAt(toks[j], k) {
					total++
				}
			}
			j++
		}
		if total%2 == 1 {
			out = append(out, toks[i:]...)
			break
		}
		out = append(out, mergeBacktickSpan(toks[i:j]))
		i = j
	}
	return out
}

// mergeBacktickSpan merges the tokens of one glued word
// containing backtick substitutions into a single word. A
// token boundary inside backticks was a space in the source
// and is restored; an inner piece carrying whitespace, a
// control character or a backslash was quoted data
// (`printf '/tmp\t%s'`, `echo ' $HOME'`) and is single-quoted
// so re-tokenizing the inner text keeps those characters as
// data instead of splitting or unescaping them away.
func mergeBacktickSpan(span []string) string {
	if len(span) == 1 {
		return span[0]
	}
	var b strings.Builder
	inBacktick := false
	writePiece := func(piece string) {
		// A piece carrying whitespace was quoted data, and
		// so was a piece with an unbalanced double quote
		// (`echo '"/tmp'`, `echo ' $HOME"'`): the quote is
		// data in eval code being built across appends, and
		// leaving the piece unquoted lost both the quote
		// and the leading space when the producer text was
		// re-tokenized (round 15 P2). A balanced pair stays
		// as written: it may be syntactic quoting.
		quotes := 0
		for i := 0; i < len(piece); i++ {
			if piece[i] == '"' && !escapedAt(piece, i) {
				quotes++
			}
		}
		if inBacktick && piece != "" &&
			!strings.Contains(piece, "'") &&
			(quotes%2 == 1 ||
				!strings.Contains(piece, "\"") &&
					strings.ContainsAny(piece, " \t\n\r\\")) {
			b.WriteString("'" + piece + "'")
			return
		}
		b.WriteString(piece)
	}
	for ti, tok := range span {
		if ti > 0 && inBacktick {
			b.WriteByte(' ')
		}
		start := 0
		for i := 0; i < len(tok); i++ {
			if tok[i] == '`' && !escapedAt(tok, i) {
				writePiece(tok[start:i])
				b.WriteByte('`')
				inBacktick = !inBacktick
				start = i + 1
			}
		}
		writePiece(tok[start:])
	}
	return b.String()
}

var appendAssignmentRe = regexp.MustCompile(`(?s)^([A-Za-z_][A-Za-z0-9_]*)\+=(.*)$`)

// namerefExpansion is the raw expansion stored for a nameref
// variable, so a use of the nameref resolves against the
// target's value at the use point.
func namerefExpansion(target string) string {
	if strings.Contains(target, "[") {
		return "${" + target + "}"
	}
	return "$" + target
}

// declareNameref records `declare -n ref=target` (also
// local/typeset): ref aliases target, so `x=$HOME; cat
// $ref/...` and `ref=$HOME; cat $x/...` are both captured.
// A target that is not statically a variable name (or element
// key) is the unknown target: uses are unknown and an
// assignment through it fails closed.
func (s *captureState) declareNameref(vars map[string][]string, ctx *checkCtx, name, value string, conditional bool) {
	value = stripSyntacticQuotes(value)
	target := ""
	if isVarName(value) {
		target = value
	} else if m := arrayElemAssignRe.FindStringSubmatch(value + "="); m != nil {
		target = m[1] + "[" + m[2] + "]"
	} else {
		for _, alt := range captureAlts(value, vars, ctx) {
			if isVarName(alt) {
				if target != "" && target != alt {
					target = "" // several possible targets
					break
				}
				target = alt
			}
		}
	}
	if s.namerefs == nil {
		s.namerefs = map[string]namerefInfo{}
	}
	cond := conditional || len(s.scopes) > 0
	s.namerefs[name] = namerefInfo{target: target, conditional: cond}
	if target == "" {
		if cond {
			unionVarAlts(vars, name, []string{unknownAlt})
		} else {
			setVarAlts(vars, name, []string{unknownAlt})
		}
		return
	}
	if cond {
		unionVarAlts(vars, name, []string{namerefExpansion(target)})
	} else {
		setVarAlts(vars, name, []string{namerefExpansion(target)})
	}
}

// assignThroughNameref mirrors an assignment to a nameref
// variable onto its target and restores the alias expansion
// as the nameref's stored value. Reports whether name is a
// nameref. union keeps the target's previous value possible.
func (s *captureState) assignThroughNameref(vars map[string][]string, name string, alts []string, union bool) bool {
	info, ok := s.namerefs[name]
	if !ok {
		return false
	}
	if info.target == "" {
		s.evalOverflow = true // assignment through an unknown nameref: fail closed
		return true
	}
	// Follow a nameref chain to its final target (round 8
	// P3): r0=$HOME through r0->r1->...->r8 sets r8, and
	// every alias keeps its expansion. A cycle fails closed.
	chain := []string{name}
	target, conditional := info.target, info.conditional
	for {
		next, isRef := s.namerefs[target]
		if !isRef || strings.Contains(target, "[") {
			break
		}
		if next.target == "" {
			s.evalOverflow = true
			return true
		}
		seen := false
		for _, seenName := range chain {
			if seenName == target {
				seen = true
			}
		}
		if seen || len(chain) > 64 {
			s.evalOverflow = true
			return true
		}
		chain = append(chain, target)
		conditional = conditional || next.conditional
		target = next.target
	}
	if union || conditional {
		unionVarAlts(vars, target, alts)
	} else {
		setVarAlts(vars, target, alts)
	}
	for _, alias := range chain {
		aliasInfo := s.namerefs[alias]
		if aliasInfo.conditional {
			unionVarAlts(vars, alias, []string{namerefExpansion(aliasInfo.target)})
		} else {
			setVarAlts(vars, alias, []string{namerefExpansion(aliasInfo.target)})
		}
	}
	return true
}

type prefixRestore struct {
	name    string
	alts    []string
	existed bool
}

// snapshotPrefix records a prefix-assigned name's
// pre-segment value once, for restorePrefixAssignments.
func (s *captureState) snapshotPrefix(vars map[string][]string, name string) {
	for _, r := range s.prefixRestores {
		if r.name == name {
			return
		}
	}
	alts, existed := vars[name]
	s.prefixRestores = append(s.prefixRestores, prefixRestore{
		name: name, alts: append([]string(nil), alts...), existed: existed})
}

// restorePrefixAssignments undoes assignment-prefix
// captures after the command they prefixed has been
// captured: a prefix before a regular command sets only
// that command's environment (`IFS= read ...` leaves IFS
// unchanged afterwards, round 17 P2).
func (s *captureState) restorePrefixAssignments(vars map[string][]string) {
	for i := len(s.prefixRestores) - 1; i >= 0; i-- {
		r := s.prefixRestores[i]
		if r.existed {
			vars[r.name] = r.alts
		} else {
			delete(vars, r.name)
		}
	}
	s.prefixRestores = nil
}

// prefixExpandVars returns the variable state expansions in
// the prefixed command's words see: the pre-prefix values,
// since word expansion happens before an assignment prefix
// takes effect (`IFS= read b <<< "${a[*]}"` joins with the
// old IFS and only read's splitting uses the empty one,
// round 17 P2).
func (s *captureState) prefixExpandVars(vars map[string][]string) map[string][]string {
	if len(s.prefixRestores) == 0 {
		return vars
	}
	out := snapshotVars(vars)
	for _, r := range s.prefixRestores {
		if r.existed {
			out[r.name] = r.alts
		} else {
			delete(out, r.name)
		}
	}
	return out
}

// recordSegmentTok records one segment token's parameter
// assignments and arithmetic side effects, skipping a
// token already recorded during the segment's sequential
// capture (see recordedTokCounts).
func (s *captureState) recordSegmentTok(tok string, vars map[string][]string, conditional bool) {
	if s.recordedTokCounts[tok] > 0 {
		s.recordedTokCounts[tok]--
		return
	}
	s.recordParamAssigns(tok, vars, conditional || codeStringTok(tok))
}

// codeStringTok reports whether tok holds assignment-shaped
// eval code with an arithmetic side effect (`t='f="${!d[++i]}"'`,
// round 22 P3): the tokenizer strips the single quotes, so
// it cannot be told from the double-quoted form that does
// expand at assignment time. Its side effects record unioned
// with the pre-value, like a trap/eval argument (round 21):
// definite recording incremented i at definition, so trap
// propagation resolved ++i past the code element.
func codeStringTok(tok string) bool {
	if !hasArithSideEffectPattern(tok) {
		return false
	}
	value := tok
	if eq := strings.IndexByte(tok, '='); eq >= 0 &&
		(isVarName(tok[:eq]) || explicitArrayElemRe.MatchString(tok) ||
			strings.HasSuffix(tok[:eq], "]")) {
		value = tok[eq+1:]
	}
	return codeShapeMatch(stripOuterQuotes(value))
}

// codeDataTok reports whether tok itself is assignment-shaped
// eval code with an arithmetic side effect (`f="${!d[++i]}"`)
// held as data rather than executed as an assignment: an
// array element, a printf -v / read / mapfile value, or a
// positional (`a=('f="${!d[++i]}"'); trap "${a[0]}" DEBUG`,
// round 23 P3). Like codeStringTok, its side effects record
// unioned with the pre-value: definite recording at capture
// incremented i, so trap propagation resolved ++i past the
// code element. A genuine assignment segment is not data and
// keeps definite recording.
func codeDataTok(tok string) bool {
	if !hasArithSideEffectPattern(tok) {
		return false
	}
	value := stripOuterQuotes(tok)
	for _, prefix := range []string{"<<<", "<<-", "<<"} {
		value = strings.TrimPrefix(value, prefix)
	}
	if m := explicitArrayElemRe.FindStringSubmatch(value); m != nil {
		value = m[3]
	}
	return codeShapeMatch(stripOuterQuotes(value))
}

// recordSegToks records a segment's tokens at segment end.
// When the command holds its arguments as data (printf -v,
// read, mapfile, set --), an assignment-shaped code token
// among them records unioned (see codeDataTok).
func (s *captureState) recordSegToks(toks []string, vars map[string][]string, conditional bool, cmd []string) {
	dataCmd := false
	if len(cmd) > 0 {
		switch filepath.Base(cmd[0]) {
		case "printf", "read", "mapfile", "readarray", "set":
			dataCmd = true
		}
	}
	// A printf format building code (`printf -v t 'f="%s"'
	// '${!d[++i]}'`, round 24 P3) holds its argument's side
	// effect as code too: definite recording incremented i
	// at capture, so trap propagation resolved ++i past the
	// code element.
	segCode := false
	for _, tok := range toks {
		if codeShapeMatch(tok) {
			segCode = true
		}
	}
	for _, tok := range toks {
		s.recordSegmentTok(tok, vars, conditional ||
			(dataCmd && (codeDataTok(tok) ||
				(segCode && hasArithSideEffectPattern(tok)))))
	}
}

// recordCapturedTok records a token's side effects at the
// point its capture expands it, so the next assignment in
// the same segment sees the updated state
// (`e="${d[i++]}" f="${!d[i]}"`), and marks it recorded
// for the segment-end pass.
func (s *captureState) recordCapturedTok(tok string, vars map[string][]string, conditional bool) {
	if s.recordedTokCounts[tok] > 0 {
		s.recordedTokCounts[tok]--
		return
	}
	s.recordParamAssigns(tok, vars, conditional || codeStringTok(tok))
	if s.recordedTokCounts == nil {
		s.recordedTokCounts = map[string]int{}
	}
	s.recordedTokCounts[tok]++
}

// captureLeadingAssignments records leading VAR=value assignments
// (including after export/declare/local/readonly/typeset) and
// returns the remaining command tokens. A standalone assignment
// replaces the value, or unions with it when conditional; an
// assignment prefix on a command keeps the previous value visible
// to same-command expansions, as before.
func (s *captureState) captureLeadingAssignments(toks []string, vars map[string][]string, ctx *checkCtx, conditional bool) []string {
	// Strip condition keywords: `if x=/tmp; then`, `while read x`.
	for len(toks) > 0 {
		switch toks[0] {
		case "if", "while", "until":
			toks = toks[1:]
			continue
		}
		break
	}
	if len(toks) > 0 && assignmentKeywords[filepath.Base(toks[0])] {
		keyword := filepath.Base(toks[0])
		if keyword == "let" {
			// let takes arithmetic expressions, not
			// assignments: record their side effects
			// in order (`let i++`, `let i=i+1`).
			for j := 1; j < len(toks); j++ {
				tok := toks[j]
				if tok == ">" || tok == ">>" || tok == "<" || tok == "<<" {
					j++
					continue
				}
				if strings.HasPrefix(tok, ">") || strings.HasPrefix(tok, "<") || tok == "--" {
					continue
				}
				recordArithSideEffects(stripOuterQuotes(tok), vars, conditional)
				s.recordCapturedTok(tok, vars, conditional)
			}
			return nil
		}
		toks = toks[1:]
		nameref := false
		unnameref := false
		for len(toks) > 0 && (strings.HasPrefix(toks[0], "-") || strings.HasPrefix(toks[0], "+")) && toks[0] != "--" {
			if keyword == "declare" || keyword == "local" || keyword == "typeset" {
				if strings.HasPrefix(toks[0], "-") && strings.Contains(toks[0][1:], "n") {
					nameref = true
				}
				if strings.HasPrefix(toks[0], "+") && strings.Contains(toks[0][1:], "n") {
					unnameref = true
				}
			}
			toks = toks[1:]
		}
		if len(toks) > 0 && toks[0] == "--" {
			toks = toks[1:]
		}
		for len(toks) > 0 {
			if m := arrayElemAssignRe.FindStringSubmatch(toks[0]); m != nil {
				s.assignArrayElement(vars, ctx, m[1], m[2], m[3] == "+", m[4], conditional)
				if keyword == "local" {
					s.markRestore(m[1])
				}
				s.recordCapturedTok(toks[0], vars, conditional)
				toks = toks[1:]
				continue
			}
			if m := varAssignmentRe.FindStringSubmatch(toks[0]); m != nil {
				if nameref {
					s.declareNameref(vars, ctx, m[1], m[2], conditional)
				} else {
					s.assignValue(vars, ctx, m[1], m[2], conditional)
				}
				s.recordCapturedTok(toks[0], vars, conditional)
				toks = toks[1:]
				continue
			}
			if m := appendAssignmentRe.FindStringSubmatch(toks[0]); m != nil {
				s.appendValue(vars, ctx, m[1], m[2], conditional)
				s.recordCapturedTok(toks[0], vars, conditional)
				toks = toks[1:]
				continue
			}
			if isVarName(toks[0]) {
				if nameref {
					s.declareNameref(vars, ctx, toks[0], "", conditional)
					toks = toks[1:]
					continue
				}
				if unnameref {
					// declare +n ref: the alias is removed
					// and ref keeps the target's current value.
					if info, ok := s.namerefs[toks[0]]; ok {
						delete(s.namerefs, toks[0])
						if alts, ok := rawAlternatives(vars, info.target); ok && info.target != "" {
							setVarAlts(vars, toks[0], alts)
						} else {
							setVarAlts(vars, toks[0], []string{unknownAlt})
						}
					}
					toks = toks[1:]
					continue
				}
				// Bare name: local/declare/typeset initialise
				// it empty (and local shadows the outer value
				// for the function body); export/readonly
				// leave the value alone.
				if keyword == "local" || keyword == "declare" || keyword == "typeset" {
					s.assignValue(vars, ctx, toks[0], "", conditional)
					if keyword == "local" {
						s.markRestore(toks[0])
					}
				}
				toks = toks[1:]
				continue
			}
			break
		}
		return toks
	}
	type assignment struct {
		name, value string
		append      bool
		index       string
		isElem      bool
		tok         string
	}
	var assigns []assignment
	for len(toks) > 0 {
		if m := arrayElemAssignRe.FindStringSubmatch(toks[0]); m != nil {
			assigns = append(assigns, assignment{name: m[1], value: m[4], append: m[3] == "+", index: m[2], isElem: true, tok: toks[0]})
			toks = toks[1:]
			continue
		}
		if m := varAssignmentRe.FindStringSubmatch(toks[0]); m != nil {
			assigns = append(assigns, assignment{name: m[1], value: m[2], tok: toks[0]})
			toks = toks[1:]
			continue
		}
		if m := appendAssignmentRe.FindStringSubmatch(toks[0]); m != nil {
			assigns = append(assigns, assignment{name: m[1], value: m[2], append: true, tok: toks[0]})
			toks = toks[1:]
			continue
		}
		break
	}
	prefix := len(toks) > 0 && !shellOperatorToken(toks[0]) &&
		!strings.HasPrefix(toks[0], ">") && !strings.HasPrefix(toks[0], "<")
	// A prefix before a POSIX special builtin persists after it
	// (review fix round 6 P2), so it is captured as a definite
	// assignment in the current scope (unioned when the segment
	// itself is conditional), even when a prior definite value
	// exists. A prefix before any other command keeps the
	// previous value visible, as before.
	special := prefix && specialBuiltins[toks[0]]
	for _, a := range assigns {
		if a.isElem {
			if prefix && !special {
				s.snapshotPrefix(vars, a.name)
				s.snapshotPrefix(vars, a.name+"["+a.index+"]")
				if _, exists := vars[a.name+"["+a.index+"]"]; exists {
					s.recordCapturedTok(a.tok, vars, conditional)
					continue
				}
			}
			s.assignArrayElement(vars, ctx, a.name, a.index, a.append, a.value, conditional && !prefix)
			s.recordCapturedTok(a.tok, vars, conditional)
			continue
		}
		if prefix && !special {
			if _, isRef := s.namerefs[a.name]; isRef {
				// A prefix through a nameref sets the
				// target for the command: union it.
				s.assignValue(vars, ctx, a.name, a.value, true)
				s.recordCapturedTok(a.tok, vars, conditional)
				continue
			}
			// The prefix value is in effect for the
			// command's own capture (`IFS= read`,
			// `IFS=/ read b <<< "${a[*]}"`), then
			// restored: it does not persist past the
			// command (round 17 P2). A prior value
			// stays recorded through the segment:
			// same-command expansions see it, not the
			// prefix (`x=$HOME; x=/tmp cat $x/...`).
			s.snapshotPrefix(vars, a.name)
			if _, exists := vars[a.name]; exists {
				s.recordCapturedTok(a.tok, vars, conditional)
				continue
			}
			if a.append {
				s.appendValue(vars, ctx, a.name, a.value, false)
			} else {
				s.assignValue(vars, ctx, a.name, a.value, false)
			}
			s.recordCapturedTok(a.tok, vars, conditional)
			continue
		}
		if a.append {
			s.appendValue(vars, ctx, a.name, a.value, conditional && !(prefix && !special))
		} else {
			s.assignValue(vars, ctx, a.name, a.value, conditional && !(prefix && !special))
		}
		s.recordCapturedTok(a.tok, vars, conditional)
	}
	return toks
}

// stripSyntacticQuotes removes the double-quote characters the
// tokenizer retained around an expansion in an assignment value:
// the quotes are assignment-time syntax, not part of the value,
// and must not suppress word-splitting at a later unquoted use
// (`x="/tmp $HOME"; cat $x/...` splits; `cat "$x/..."` does not).
// Only top-level quotes are syntax of this value: a quote inside
// a command substitution, backticks or a ${...} word belongs to
// that inner word (`x=$(echo " $HOME")` — stripping the inner
// quotes unquoted the producer's leading space and the captured
// value lost it, round 10 P2), and an escaped quote is data.
func stripSyntacticQuotes(value string) string {
	stripped, _ := stripTopLevelQuotes(value)
	return stripped
}

// stripTopLevelQuotes is stripSyntacticQuotes reporting whether
// any top-level quote was removed.
func stripTopLevelQuotes(value string) (string, bool) {
	if !strings.Contains(value, "\"") {
		return value, false
	}
	var b strings.Builder
	removed := false
	parenDepth, braceDepth := 0, 0
	backtick, inSingle, inDouble := false, false, false
	for i := 0; i < len(value); i++ {
		c := value[i]
		switch {
		case inSingle:
			b.WriteByte(c)
			if c == '\'' {
				inSingle = false
			}
		case c == '\\' && i+1 < len(value):
			b.WriteByte(c)
			b.WriteByte(value[i+1])
			i++
		case c == '\'' && parenDepth == 0 && braceDepth == 0 && !backtick && !inDouble:
			inSingle = true
			b.WriteByte(c)
		case c == '`' && braceDepth == 0:
			backtick = !backtick
			b.WriteByte(c)
		case c == '$' && i+1 < len(value) && value[i+1] == '{' && !backtick:
			braceDepth++
			b.WriteByte(c)
		case c == '}' && braceDepth > 0 && !backtick:
			braceDepth--
			b.WriteByte(c)
		case c == '(' && !backtick && braceDepth == 0 &&
			(parenDepth > 0 || (i > 0 && (value[i-1] == '$' ||
				value[i-1] == '<' || value[i-1] == '>'))):
			parenDepth++
			b.WriteByte(c)
		case c == ')' && parenDepth > 0 && !backtick && braceDepth == 0:
			parenDepth--
			b.WriteByte(c)
		case c == '"' && parenDepth == 0 && braceDepth == 0 && !backtick:
			removed = true // top-level syntactic quote: drop it
			inDouble = !inDouble
		default:
			b.WriteByte(c)
		}
	}
	return b.String(), removed
}

// joinValueAlts captures "$*"/"$@" (and ${*}/${@} operator
// forms) and whole-array expansions (${a[@]}, ${a[*]} and
// their operator forms) in an assignment value at assignment
// time (rounds 8 and 15 P2): an assignment RHS does not
// word-split, quoted or not, so the value is the elements
// joined with the separator in effect then, empty fields
// preserved. Storing the raw expansion instead resolved it
// at the use site as a field union, losing the joined value
// a later re-split indexes. A positional operator form
// (${*:-word}) is rewritten onto a synthetic variable
// holding the joined alternatives, so the operator applies
// to the join; a whole-array operator transforms the element
// sequence before joining (joinedArrayAlts). A whole-array
// expansion inside a command substitution is left to the
// producer capture, where it is an argument, not a join.
// Other expansions stay raw.
func (s *captureState) joinValueAlts(value string, vars map[string][]string, ctx *checkCtx) []string {
	alts := []string{""}
	rest := value
	for len(rest) > 0 {
		// Producer spans in rest: a whole-array expansion
		// inside one is a producer argument, not a join.
		var producerSpans [][2]int
		for i := 0; i < len(rest); i++ {
			if rest[i] == '\\' && i+1 < len(rest) {
				i++
				continue
			}
			if rest[i] == '`' {
				if end := strings.IndexByte(rest[i+1:], '`'); end >= 0 {
					producerSpans = append(producerSpans, [2]int{i, i + 1 + end + 1})
					i += end + 1
				}
				continue
			}
			if rest[i] == '$' && i+1 < len(rest) && rest[i+1] == '(' {
				if w := scanParenGroup(rest[i:]); w > 0 {
					producerSpans = append(producerSpans, [2]int{i, i + w})
					i += w - 1
				}
			}
		}
		inProducer := func(pos int) bool {
			for _, span := range producerSpans {
				if pos >= span[0] && pos < span[1] {
					return true
				}
			}
			return false
		}
		// Find the next join occurrence.
		idx, width, at, tail := -1, 0, false, ""
		arrayName, arrayStar, arrayTail := "", false, ""
		for i := 0; i+1 < len(rest); i++ {
			if rest[i] != '$' || (i > 0 && rest[i-1] == '\\') {
				continue
			}
			switch {
			case rest[i+1] == '*' || rest[i+1] == '@':
				idx, width, at = i, 2, rest[i+1] == '@'
			case rest[i+1] == '{':
				content, w, ok := scanBraced(rest[i:])
				if !ok || content == "" {
					continue
				}
				if content[0] == '*' || content[0] == '@' {
					if len(content) > 1 && content[1] == '[' {
						continue // ${@[...]} is not a join form
					}
					idx, width, at, tail = i, w, content[0] == '@', content[1:]
					break
				}
				name, nameTail := splitVarName(content)
				if name == "" || !isVarStart(name[0]) || len(nameTail) < 3 ||
					nameTail[0] != '[' || (nameTail[1] != '@' && nameTail[1] != '*') ||
					nameTail[2] != ']' || inProducer(i) {
					continue
				}
				idx, width = i, w
				arrayName, arrayStar, arrayTail = name, nameTail[1] == '*', nameTail[3:]
			default:
				continue
			}
			break
		}
		if idx < 0 {
			for i := range alts {
				alts[i] += rest
			}
			break
		}
		var replacements []string
		if arrayName != "" {
			replacements = joinedArrayAlts(arrayName, arrayStar, arrayTail, vars, ctx)
		} else {
			joined := joinedPositionalAlts(vars, at)
			if tail == "" {
				replacements = joined
			} else {
				s.joinSeq++
				synthetic := "__orion_join" + strconv.Itoa(s.joinSeq)
				setVarAlts(vars, synthetic, joined)
				replacements = []string{"${" + synthetic + tail + "}"}
			}
		}
		for _, r := range replacements {
			if r == overflowAlt {
				return []string{overflowAlt}
			}
		}
		var next []string
		for _, alt := range alts {
			for _, r := range replacements {
				next = append(next, alt+rest[:idx]+r)
			}
		}
		if len(next) > maxUnionAlts {
			return []string{overflowAlt}
		}
		alts = dedupeAlts(next)
		rest = rest[idx+width:]
	}
	return alts
}

// codeAssignQuoteRe matches an assignment-shaped value with a
// quoted right-hand side (`x="/tmp $HOME"`, `export x="..."`,
// `a[0]+="..."`), possibly after a statement separator: eval
// code held in a variable, see assignmentValueAlts.
var codeAssignQuoteRe = regexp.MustCompile(`(?s)(^\s*|[;\n]\s*)(export\s+|declare\s+|local\s+|readonly\s+|typeset\s+)?[A-Za-z_][A-Za-z0-9_]*(\[[^]]*\])?\+?="`)

// codeShapeRe matches eval-code shapes beyond the quoted
// assignment: an unquoted or keyword-prefixed assignment
// (`f=${!d[++i]}`, `declare f="..."`), one after a separator
// or leading whitespace (`:; f="..."`, ` f="..."`), or an
// eval/source command (`eval "${!d[++i]}"`) — the round-24
// P3 trap code-string shapes. Held as data through the
// capture channels, such code must keep its raw text and
// record its side effects unioned, exactly as the quoted
// assignment shape does.
var codeShapeRe = regexp.MustCompile(`(?s)(^|[;\n]|&&|\|\||\{|\()\s*(export\s+|declare\s+|local\s+|readonly\s+|typeset\s+)?[A-Za-z_][A-Za-z0-9_]*(\[[^]]*\])?\+?=|(^|[;\n]|&&|\|\||\{|\()\s*(eval|source)\s`)

// codeShapeMatch reports whether s is eval-code-shaped (see
// codeShapeRe), with quote markers read as the whitespace
// they protect (`declare<marker> f="..."`).
func codeShapeMatch(s string) bool {
	s = strings.ReplaceAll(strings.ReplaceAll(s, quoteMarkStart, " "), quoteMarkEnd, " ")
	return codeShapeRe.MatchString(s)
}

// codeRawShape reports whether s's raw text must be kept as
// a further alternative beside its expansion: the quoted
// assignment shape (round 11) or any code shape carrying an
// arithmetic side effect, whose expansion at capture time
// would resolve the side effect past the element the code
// reads when it later runs (round 24 P3).
func codeRawShape(s string) bool {
	s = strings.ReplaceAll(strings.ReplaceAll(s, quoteMarkStart, " "), quoteMarkEnd, " ")
	return codeAssignQuoteRe.MatchString(s) ||
		(hasArithSideEffectPattern(s) && codeShapeRe.MatchString(s))
}

// assignmentValueAlts returns the alternatives an assignment
// value captures: the join capture above, then static
// command-substitution producers (`x=$(echo $HOME)`); any
// other substitution output is unknown.
func (s *captureState) assignmentValueAlts(value string, vars map[string][]string, ctx *checkCtx) []string {
	stripped, removed := stripTopLevelQuotes(value)
	values := []string{stripped}
	if removed {
		// The token cannot tell a syntactic retained quote
		// in an assignment-shaped value (`c=x="/tmp $HOME"`,
		// value x=/tmp $HOME) from a quote that was data
		// inside single quotes (`c='x="/tmp $HOME"'`, value
		// x="/tmp $HOME" — eval code whose quoted
		// whitespace must survive, round 10 P2): both
		// readings are alternatives and outcomes union, as
		// elsewhere when tokenizing loses the quoting. The
		// unstripped reading is limited to assignment-shaped
		// code values: for an ordinary quoted value
		// (`x="/tmp $HOME"`, `x=/tmp" $HOME"`) it would
		// invent a quoted field the shell never produces.
		if codeAssignQuoteRe.MatchString(value) {
			values = append(values, value)
		} else if strings.ContainsAny(value, "`") ||
			strings.Contains(value, "$(") {
			// A producer component glued to a quoted
			// component (`c=`echo 'x='`'"/tmp $HOME"'`,
			// value `echo x=`"/tmp $HOME"): stripping
			// the retained quotes before capture lost
			// the quote-as-data reading, because the
			// joined word only becomes assignment-
			// shaped eval code once the producer text
			// lands (round 13 P2). The unstripped
			// reading unions; for an ordinary glued
			// value its alternatives coincide with the
			// stripped reading's.
			values = append(values, value)
		}
		if len(value) >= 2 && value[0] == '"' && value[len(value)-1] == '"' {
			// A double-quoted value whose exact text
			// contains quote characters
			// (`c="x=\"/tmp<TAB>\$HOME\""` is the eval
			// code x="/tmp<TAB>$HOME"): the unescaped
			// exact reading is a further alternative.
			if exact := unescapeEvalDoubleQuoted(value[1 : len(value)-1]); strings.Contains(exact, "\"") {
				values = append(values, exact)
			}
		}
	}
	var out []string
	for _, v := range values {
		for _, alt := range s.joinValueAlts(v, vars, ctx) {
			if strings.Contains(alt, "$(") || strings.Contains(alt, "`") || strings.Contains(alt, "$[") {
				out = append(out, captureAltsUnsplit(alt, vars, ctx)...)
			} else {
				out = append(out, alt)
			}
		}
	}
	if !strings.Contains(value, "$(") && !strings.Contains(value, "`") &&
		codeAssignRe.MatchString(value) &&
		(strings.Contains(value, "[@]") || strings.Contains(value, "[*]") ||
			strings.Contains(value, "$*") || strings.Contains(value, "$@")) {
		// Assignment-shaped eval code holding a join
		// expansion (`c='b=${a[@]}'`, `c='b="$*"'`): the
		// token cannot tell it from a plain value with an
		// inner `name=` (`c=b=${a[@]}`), and materializing
		// the join here rewrote the code to `b=/tmp $HOME`,
		// losing the inner assignment's own join capture
		// at eval time (round 15 P2). The raw code reading
		// unions, as elsewhere when tokenizing loses the
		// quoting.
		out = append(out, value)
	}
	// Eval code (or a slash-joined value) copied through
	// another variable, array element or positional
	// (`e="$c"`, `e=$c`, `declare e="$c"`, `d[0]="$c"`,
	// round 16 P2): the stored reference expands with the
	// data quotes stripped, so the quote-as-data reading
	// of the recorded source unions here, at the copy.
	out = append(out, codeCopyAlts(value, vars, ctx)...)
	out = append(out, markedCopyAlts(value, vars, ctx)...)
	if codeRawShape(value) {
		// Eval code held in a variable or explicit array
		// element (`t='f=${!d[++i]}'`, `a=([0]='f="..."')`,
		// round 24 P3): expanding the value at capture
		// resolved the side effect and lost the code text
		// the trap later runs, for every shape but the
		// quoted assignment. The raw code reading unions.
		out = append(out, stripOuterQuotes(value))
	}
	if hasArithSideEffectPattern(value) {
		// A copy whose subscript/slice carries a side
		// effect (`e="${d[++i]}"`, round 22 P2): the
		// stored literal reference re-evaluates the
		// increment at a later use, by which time i has
		// already moved past the element the copy took,
		// so the materialized value at assignment time
		// unions here. (`&=`/`|=` copies only worked
		// because re-evaluating them is idempotent.)
		for _, raw := range rawWordTexts(value, vars, ctx) {
			out = append(out, stripOuterQuotes(raw))
		}
		if strings.Contains(value, "${") {
			if res := expandParamVariants(stripped, vars, "", ""); !res.unknown() && !res.failClosed {
				for _, v := range res.variants {
					out = append(out, v.text)
				}
			}
		}
		// A whole arithmetic expansion value is its
		// numeric result, not the literal text a later
		// use would re-evaluate (`e=$((i+=1))`).
		if expr, ok := wholeArithExpr(stripped); ok {
			if vals, resolved := arithAlternatives(expr, vars); resolved {
				for _, v := range vals {
					out = append(out, strconv.Itoa(v))
				}
			}
		}
	}
	return dedupeAlts(out)
}

// codeAssignRe matches an assignment-shaped value
// (`b=${a[@]}`, `export b="$*"`, `x=1; b=${a[*]}`): eval
// code held in a variable, see assignmentValueAlts.
var codeAssignRe = regexp.MustCompile(`(?s)(^|[;\n]\s*)(export\s+|declare\s+|local\s+|readonly\s+|typeset\s+)?[A-Za-z_][A-Za-z0-9_]*(\[[^]]*\])?\+?=`)

// wholeArithExpr returns the inner expression when value is
// exactly one $((...)) or $[...] expansion.
func wholeArithExpr(value string) (string, bool) {
	value = strings.TrimSpace(value)
	if strings.HasPrefix(value, "$((") && scanParenGroup(value) == len(value) && len(value) >= 5 {
		return value[3 : len(value)-2], true
	}
	if strings.HasPrefix(value, "$[") && strings.HasSuffix(value, "]") &&
		strings.IndexByte(value, ']') == len(value)-1 {
		return value[2 : len(value)-1], true
	}
	return "", false
}

func (s *captureState) assignValue(vars map[string][]string, ctx *checkCtx, name, value string, conditional bool) {
	alts := s.assignmentValueAlts(value, vars, ctx)
	if s.assignThroughNameref(vars, name, alts, conditional) {
		return
	}
	if conditional {
		unionVarAlts(vars, name, alts)
		return
	}
	setVarAlts(vars, name, alts)
}

func (s *captureState) appendValue(vars map[string][]string, ctx *checkCtx, name, value string, conditional bool) {
	prevName := name
	if info, isRef := s.namerefs[name]; isRef && info.target != "" {
		prevName = info.target
	}
	prev, ok := rawAlternatives(vars, prevName)
	if !ok {
		prev = []string{""}
	}
	values := s.assignmentValueAlts(value, vars, ctx)
	var alts []string
	for _, p := range prev {
		for _, v := range values {
			if p == unknownAlt || p == overflowAlt || v == unknownAlt || v == overflowAlt {
				alts = append(alts, unknownAlt)
			} else {
				alts = append(alts, p+v)
			}
		}
		if p != unknownAlt && p != overflowAlt &&
			strings.Contains(p, "=") {
			// Append split at the = (`c='x='; c+='"/tmp
			// $HOME"'`): neither half alone is
			// assignment-shaped, so the quote-as-data
			// reading of the concatenation is a further
			// alternative (round 11 P2). A producer
			// append (`c+=` + "`echo '"/tmp $HOME"'`" + `)
			// contributes its raw output text the same
			// way; expanding it first stripped the
			// quotes that are data in the eval code
			// (round 14 P2).
			alts = append(alts, codeRawAlts(p+value)...)
			for _, raw := range rawWordTexts(value, vars, ctx) {
				alts = append(alts, codeRawAlts(p+raw)...)
			}
		}
	}
	if s.assignThroughNameref(vars, name, alts, conditional) {
		return
	}
	if conditional {
		unionVarAlts(vars, name, alts)
		return
	}
	setVarAlts(vars, name, alts)
}

// assignArrayElement records a[index]=value: the element key
// holds the value and the array name unions it, so ${a[index]}
// and ${a[@]} both resolve. A computed index unions the value
// into every known element key.
func (s *captureState) assignArrayElement(vars map[string][]string, ctx *checkCtx, name, index string, appendMode bool, value string, conditional bool) {
	if conditional {
		unionVarAlts(vars, emptyArrayMarker(name), []string{""})
	} else {
		setVarAlts(vars, emptyArrayMarker(name), []string{""})
	}
	values := s.assignmentValueAlts(value, vars, ctx)
	assignKey := func(key string) {
		alts := values
		if appendMode {
			prev, ok := rawAlternatives(vars, key)
			if !ok {
				prev = []string{""}
			}
			alts = nil
			for _, p := range prev {
				for _, v := range values {
					if p == unknownAlt || p == overflowAlt || v == unknownAlt || v == overflowAlt {
						alts = append(alts, unknownAlt)
					} else {
						alts = append(alts, p+v)
					}
				}
				if p != unknownAlt && p != overflowAlt &&
					strings.Contains(p, "=") {
					alts = append(alts, codeRawAlts(p+value)...)
					for _, raw := range rawWordTexts(value, vars, ctx) {
						alts = append(alts, codeRawAlts(p+raw)...)
					}
				}
			}
		}
		if conditional {
			unionVarAlts(vars, key, alts)
		} else {
			setVarAlts(vars, key, alts)
		}
		unionVarAlts(vars, name, alts)
		s.mirrorNamerefArray(vars, name, conditional)
	}
	if isAllDigits(index) {
		assignKey(name + "[" + index + "]")
		return
	}
	if keys, unknown := arrayIndexAlternatives(index, vars, ctx); !unknown {
		for _, key := range keys {
			assignKey(name + "[" + key + "]")
		}
		return
	}
	keys := arrayElementKeys(vars, name)
	if len(keys) == 0 {
		keys = []string{name + "[0]"}
	}
	for _, key := range keys {
		// Computed index may hit any element: union, never replace.
		unionVarAlts(vars, key, values)
	}
	unionVarAlts(vars, name, values)
}

// mirrorNamerefArray copies element keys recorded under a
// nameref name onto its target array (declare -n ref=a;
// ref=($HOME) sets a[0]).
func (s *captureState) mirrorNamerefArray(vars map[string][]string, name string, conditional bool) {
	info, ok := s.namerefs[name]
	if !ok || info.target == "" || strings.Contains(info.target, "[") {
		return
	}
	for key, tokens := range vars {
		if strings.HasPrefix(key, name+"[") {
			targetKey := info.target + key[len(name):]
			if conditional || info.conditional {
				unionVarAlts(vars, targetKey, altsOfTokens(tokens))
			} else {
				setVarAlts(vars, targetKey, altsOfTokens(tokens))
			}
		}
	}
	if alts, ok := rawAlternatives(vars, name); ok {
		if conditional || info.conditional {
			unionVarAlts(vars, info.target, alts)
		} else {
			setVarAlts(vars, info.target, alts)
		}
		setVarAlts(vars, name, []string{namerefExpansion(info.target)})
	}
}

func (s *captureState) markRestore(name string) {
	for i := len(s.scopes) - 1; i >= 0; i-- {
		if s.scopes[i].kind == "brace" {
			s.scopes[i].restore[name] = true
			return
		}
	}
}

func isVarName(s string) bool {
	if s == "" || !isVarStart(s[0]) {
		return false
	}
	for i := 0; i < len(s); i++ {
		if !isVarNameChar(s[i]) {
			return false
		}
	}
	return true
}

// captureFor records a for/select loop variable's possible values:
// every list item's expansion branches, or the positional
// parameters for `for x; do`. An empty list leaves the variable
// unchanged. The value is definite inside the loop body (scope
// merge unions it with the pre-loop value afterwards, unless the
// loop definitely ran with a non-empty list).
func (s *captureState) captureFor(cmd []string, vars map[string][]string, ctx *checkCtx, conditional bool) {
	if len(cmd) < 2 || !isVarName(cmd[1]) {
		return
	}
	name := cmd[1]
	var alts []string
	switch {
	case len(cmd) == 2:
		// for x; do — iterate the positional parameters.
		alts = positionalAlts(vars)
	case cmd[2] == "in":
		if len(cmd) == 3 {
			return // empty list: variable unchanged
		}
		// Every split field is an iteration value, including
		// fields from an embedded $@ (pre$@ iterates pre$1,
		// then $2, ...).
		seqs, overflow := argFieldSequences(cmd[3:], vars, ctx)
		if overflow {
			alts, _ = argFieldUnion(cmd[3:], vars, ctx)
		} else {
			for _, seq := range seqs {
				alts = append(alts, seq...)
			}
		}
		if len(alts) == 0 {
			return // list expands to no fields: variable unchanged
		}
	default:
		return
	}
	if s.assignThroughNameref(vars, name, alts, conditional) {
		s.markDefinite(name)
		return
	}
	if conditional {
		unionVarAlts(vars, name, alts)
		return
	}
	setVarAlts(vars, name, alts)
	s.markDefinite(name)
}

// positionalAlts returns every recorded positional parameter value,
// or the unknown alternative when none is recorded.
func positionalAlts(vars map[string][]string) []string {
	var alts []string
	for i := 1; i <= 64; i++ {
		if recorded, ok := rawAlternatives(vars, strconv.Itoa(i)); ok {
			alts = append(alts, recorded...)
		}
	}
	if len(alts) == 0 {
		return []string{unknownAlt}
	}
	return dedupeAlts(alts)
}

func maxPositional(vars map[string][]string) int {
	max := 0
	for i := 1; i <= 64; i++ {
		if _, ok := vars[strconv.Itoa(i)]; ok {
			max = i
		}
	}
	return max
}

// captureSet records `set -- args` (and `set args`) positional
// parameters. Option-only forms (`set -e`, `set -o pipefail`)
// leave the positionals alone.
func (s *captureState) captureSet(args []string, vars map[string][]string, ctx *checkCtx, conditional bool) {
	var positional []string
	i := 0
	for i < len(args) {
		tok := args[i]
		if tok == "--" {
			positional = args[i+1:]
			break
		}
		if len(tok) > 1 && (tok[0] == '-' || tok[0] == '+') {
			if tok == "-o" || tok == "+o" {
				i += 2
				continue
			}
			i++
			continue
		}
		positional = args[i:]
		break
	}
	if positional == nil {
		return // options only: positionals unchanged
	}
	// Redirections are not positional parameters.
	var filtered []string
	for j := 0; j < len(positional); j++ {
		tok := positional[j]
		if tok == ">" || tok == ">>" || tok == "<" || tok == "<<" || tok == "<<<" {
			j++
			continue
		}
		if strings.HasPrefix(tok, ">") || strings.HasPrefix(tok, "<") {
			continue
		}
		filtered = append(filtered, tok)
	}
	s.assignPositionals(filtered, vars, ctx, conditional)
}

func (s *captureState) assignPositionals(args []string, vars map[string][]string, ctx *checkCtx, conditional bool) {
	// Expand before overwriting: `set -- $2 $1` and `set -- $@`
	// read the old positionals. Each split field becomes its
	// own positional (review fix round 6 P2).
	seqs, overflow := argFieldSequences(args, vars, ctx)
	if overflow {
		// Every position unions every field.
		fields, maxLen := argFieldUnion(args, vars, ctx)
		seqs = nil
		for _, f := range fields {
			seq := make([]string, maxLen)
			for i := range seq {
				seq[i] = f
			}
			seqs = append(seqs, seq)
		}
	}
	setPositionalSequences(vars, seqs, conditional, true)
}

// setPositionalSequences records the possible positional
// parameter lists: position i unions the i-th field of every
// sequence ("" when a sequence is shorter), positions past the
// longest sequence are cleared, and $@/$* union every field.
func setPositionalSequences(vars map[string][]string, seqs [][]string, conditional, clearBeyond bool) {
	oldMax := maxPositional(vars)
	maxLen := 0
	var allAlts []string
	for _, seq := range seqs {
		if len(seq) > maxLen {
			maxLen = len(seq)
		}
		allAlts = append(allAlts, seq...)
	}
	for pos := 1; pos <= maxLen; pos++ {
		var alts []string
		for _, seq := range seqs {
			if pos <= len(seq) {
				alts = append(alts, seq[pos-1])
			} else {
				alts = append(alts, "")
			}
		}
		name := strconv.Itoa(pos)
		if conditional {
			unionVarAlts(vars, name, alts)
		} else {
			setVarAlts(vars, name, alts)
		}
	}
	for pos := maxLen + 1; clearBeyond && pos <= oldMax; pos++ {
		name := strconv.Itoa(pos)
		if conditional {
			unionVarAlts(vars, name, []string{""})
		} else {
			delete(vars, name)
		}
	}
	if len(allAlts) == 0 {
		allAlts = []string{""}
	}
	if conditional {
		unionVarAlts(vars, "@", allAlts)
		unionVarAlts(vars, "*", allAlts)
	} else {
		setVarAlts(vars, "@", allAlts)
		setVarAlts(vars, "*", allAlts)
	}
}

// captureShift records `shift [n]`: positional parameters move
// down, an unknown count unions every reachable position.
func (s *captureState) captureShift(args []string, vars map[string][]string, ctx *checkCtx, conditional bool) {
	max := maxPositional(vars)
	if max == 0 {
		return // positionals unknown: still unknown after shift
	}
	count := 1
	known := true
	if len(args) > 0 && !strings.HasPrefix(args[0], ">") && !strings.HasPrefix(args[0], "<") {
		if n, err := strconv.Atoi(args[0]); err == nil {
			count = n
		} else {
			// shift $n with a statically-known numeric value.
			alts := captureAlts(args[0], vars, ctx)
			if len(alts) == 1 {
				if n, err := strconv.Atoi(alts[0]); err == nil {
					count = n
				} else {
					known = false
				}
			} else {
				known = false
			}
		}
	}
	old := map[int][]string{}
	for i := 1; i <= max; i++ {
		if alts, ok := rawAlternatives(vars, strconv.Itoa(i)); ok {
			old[i] = alts
		}
	}
	var allAlts []string
	for i := 1; i <= max; i++ {
		var alts []string
		if known {
			if shifted, ok := old[i+count]; ok {
				alts = shifted
			} else {
				alts = []string{""}
			}
		} else {
			for j := i; j <= max; j++ {
				alts = append(alts, old[j]...)
			}
			alts = append(alts, "")
		}
		name := strconv.Itoa(i)
		if conditional {
			unionVarAlts(vars, name, alts)
		} else {
			setVarAlts(vars, name, alts)
		}
		allAlts = append(allAlts, alts...)
	}
	if conditional {
		unionVarAlts(vars, "@", allAlts)
		unionVarAlts(vars, "*", allAlts)
	} else {
		setVarAlts(vars, "@", allAlts)
		setVarAlts(vars, "*", allAlts)
	}
}

// parseReadNames extracts the variable names a read segment
// assigns, skipping flags (and the arguments of flags that take
// one) and redirections.
func parseReadNames(cmd []string) []string {
	var names []string
	args := cmd[1:]
	for i := 0; i < len(args); i++ {
		tok := args[i]
		switch {
		case tok == "--":
			for _, rest := range args[i+1:] {
				if isVarName(rest) {
					names = append(names, rest)
				}
			}
			return names
		case tok == ">" || tok == ">>" || tok == "<" || tok == "<<" || tok == "<<<":
			i++ // operator and target
		case strings.HasPrefix(tok, ">") || strings.HasPrefix(tok, "<"):
			// glued redirection
		case strings.HasPrefix(tok, "-") && len(tok) > 1:
			// Flags taking an argument: -p prompt, -n/-N count,
			// -t timeout, -u fd, -d delim, -i text, -a array.
			for j := 1; j < len(tok); j++ {
				switch tok[j] {
				case 'p', 'n', 'N', 't', 'u', 'd', 'i', 'a':
					if tok[j] == 'a' {
						// -a name: the array name is captured
						// like a single variable (union of fields).
						if j+1 < len(tok) {
							names = append(names, tok[j+1:])
						} else if i+1 < len(args) {
							names = append(names, args[i+1])
							i++
						}
					} else if j+1 >= len(tok) && i+1 < len(args) {
						i++ // flag argument is the next token
					}
					j = len(tok)
				}
			}
		case isVarName(tok):
			names = append(names, tok)
		}
	}
	return names
}

// parseMapfileNames extracts the array name a mapfile/readarray
// segment assigns (default MAPFILE).
func parseMapfileNames(cmd []string) []string {
	args := cmd[1:]
	for i := 0; i < len(args); i++ {
		tok := args[i]
		switch {
		case tok == "--":
			if i+1 < len(args) && isVarName(args[i+1]) {
				return []string{args[i+1]}
			}
			return []string{"MAPFILE"}
		case tok == ">" || tok == ">>" || tok == "<" || tok == "<<" || tok == "<<<":
			i++
		case strings.HasPrefix(tok, ">") || strings.HasPrefix(tok, "<"):
		case strings.HasPrefix(tok, "-") && len(tok) > 1:
			// -t takes no argument; -n/-O/-s/-u/-C/-c/-d do.
			for j := 1; j < len(tok); j++ {
				switch tok[j] {
				case 'n', 'O', 's', 'u', 'C', 'c', 'd':
					if j+1 >= len(tok) && i+1 < len(args) {
						i++
					}
					j = len(tok)
				}
			}
		case isVarName(tok):
			return []string{tok}
		}
	}
	return []string{"MAPFILE"}
}

// readIFSAlternatives returns the IFS values a read segment
// can split on: an IFS= assignment prefix on the segment
// (expanded, so IFS=$t with a tab in t splits on tab), else
// the recorded IFS alternatives. Several possible values stay
// alternatives (round 9), not one unioned delimiter set and
// not a fall back to the default.
func readIFSAlternatives(seg segmentInfo, vars map[string][]string) []string {
	for _, tok := range seg.toks {
		if strings.HasPrefix(tok, "IFS=") {
			value := stripSyntacticQuotes(tok[len("IFS="):])
			res := expandParamVariants(value, vars, "", "")
			if res.unknown() || len(res.variants) == 0 {
				return []string{" \t\n"}
			}
			var out []string
			for _, v := range res.variants {
				out = append(out, v.text)
			}
			return dedupeAlts(out)
		}
		if filepath.Base(tok) == "read" || filepath.Base(tok) == "mapfile" {
			break
		}
	}
	return ifsAlternatives(vars)
}

// readHasEmptyDelim reports whether a read segment uses -d ”
// (read the whole input, NUL-delimited).
func readHasEmptyDelim(cmd []string) bool {
	for i, tok := range cmd {
		if tok == "-d" && i+1 < len(cmd) && cmd[i+1] == "" {
			return true
		}
	}
	return false
}

// captureRead records what a read segment assigns: statically
// known lines from an associated heredoc/herestring or an
// echo/printf pipeline producer, otherwise the unknown value
// (input from a file or the terminal stays in the documented
// unresolvable-variable class — and overwrites any previous known
// value, so `x=$HOME; read x < file; cat $x/...` is not refused on
// the stale value).
// readHasArrayFlag reports whether a read segment uses -a.
func readHasArrayFlag(cmd []string) bool {
	for _, tok := range cmd[1:] {
		if strings.HasPrefix(tok, "-") && strings.Contains(tok[1:], "a") {
			return true
		}
	}
	return false
}

// assignReadArrayElements records mapfile/read -a elements
// under name[index] keys, so ${a[0]} resolves precisely instead
// of through the whole-array union. Unknown input makes the
// elements unknown.
func (s *captureState) assignReadArrayElements(name string, lines []string, literal, isMapfile bool, ifsAlts []string, vars, expandVars map[string][]string, ctx *checkCtx, union, definite bool) {
	assignKey := func(key string, alts []string) {
		if union {
			unionVarAlts(vars, key, alts)
		} else {
			setVarAlts(vars, key, alts)
		}
		if definite {
			s.markDefinite(key)
		}
	}
	if lines == nil {
		keys := arrayElementKeys(vars, name)
		if len(keys) == 0 {
			keys = []string{name + "[0]"}
		}
		for _, key := range keys {
			assignKey(key, []string{unknownAlt})
		}
		return
	}
	if len(lines) > maxCaptureLines {
		assignKey(name+"[0]", []string{overflowAlt})
		return
	}
	perIndex := map[int][]string{}
	maxIndex := -1
	add := func(i int, value string) {
		if literal {
			value = escapeLiteralAlt(value)
		}
		perIndex[i] = append(perIndex[i], value)
		if i > maxIndex {
			maxIndex = i
		}
	}
	for li, line := range lines {
		var texts []string
		if literal {
			texts = []string{line}
		} else {
			if codeRawShape(line) {
				// Read-captured eval code in an element
				// (`mapfile -t a <<<'f="${!d[++i]}"'`,
				// round 23 P3): the raw line is a further
				// alternative beside its expansion, as
				// for a scalar read (round 11 P2) — the
				// expansion alone resolved ++i at capture
				// time and lost the code the trap runs.
				texts = append(texts, line)
			}
			// Whole-array join / copied eval code in
			// the line (`read -a b <<< "${a[*]}"`,
			// `mapfile -t b <<< "${a[*]}"`, round 16
			// P2): the joined reading is a further
			// line text beside the element union.
			for _, joined := range joinedWordAlts(line, expandVars, ctx) {
				texts = append(texts, stripOuterQuotes(joined))
			}
			texts = append(texts, codeCopyAlts(line, expandVars, ctx)...)
			seen := map[string]bool{}
			for _, cwd := range ctx.cwds {
				for _, pwd := range ctx.pwdValues(expandVars, cwd) {
					for _, oldpwd := range ctx.oldPwdValuesFor(expandVars) {
						res := expandParamVariants(line, expandVars, pwd, oldpwd)
						if res.failClosed {
							add(0, overflowAlt)
						}
						if res.unknown() {
							add(0, unknownAlt)
						}
						for _, v := range res.variants {
							if !seen[v.text] {
								seen[v.text] = true
								texts = append(texts, v.text)
							}
						}
					}
				}
			}
		}
		for _, text := range texts {
			if isMapfile {
				add(li, text)
				continue
			}
			for _, ifs := range ifsAlts {
				var fields []string
				if ifs == "" {
					fields = []string{text}
				} else {
					fields = splitMarkedFields(text, ifs)
				}
				for i, f := range fields {
					add(i, f)
				}
			}
		}
	}
	for i := 0; i <= maxIndex; i++ {
		assignKey(name+"["+strconv.Itoa(i)+"]", perIndex[i])
	}
	if !union {
		for _, key := range arrayElementKeys(vars, name) {
			var n int
			if _, err := parseArrayIndex(key, name, &n); err == nil && n > maxIndex {
				delete(vars, key)
			}
		}
	}
}

func (s *captureState) captureRead(idx int, seg segmentInfo, cmd []string, vars map[string][]string, ctx *checkCtx, conditional bool) {
	isMapfile := filepath.Base(cmd[0]) == "mapfile" || filepath.Base(cmd[0]) == "readarray"
	var names []string
	if isMapfile {
		names = parseMapfileNames(cmd)
	} else {
		names = parseReadNames(cmd)
	}
	if len(names) == 0 {
		names = []string{"REPLY"}
	}
	ifsAlts := readIFSAlternatives(seg, vars)
	expandVars := s.prefixExpandVars(vars)
	arrayCapture := isMapfile || readHasArrayFlag(cmd)
	var arrayLines []string
	arrayLiteral := false
	// union reports whether the previous value stays possible
	// after this segment (a conditional read that may not run, a
	// pipeline read that does not persist); definite marks the
	// variable definite for the enclosing scope merge (a loop
	// variable whose value the loop definitely set).
	assign := func(varAlts map[string][]string, union, definite bool) {
		if arrayCapture && len(names) == 1 {
			s.assignReadArrayElements(names[0], arrayLines, arrayLiteral, isMapfile,
				ifsAlts, vars, expandVars, ctx, union, definite)
		}
		for _, name := range names {
			alts := varAlts[name]
			if len(alts) == 0 {
				alts = []string{""}
			}
			if s.assignThroughNameref(vars, name, alts, union) {
				if definite {
					s.markDefinite(name)
				}
				continue
			}
			if union {
				unionVarAlts(vars, name, alts)
			} else {
				setVarAlts(vars, name, alts)
			}
			if definite {
				s.markDefinite(name)
			}
		}
	}
	condAndOr := hasSep(seg.sepsBefore, "&&") || hasSep(seg.sepsBefore, "||")
	loopHeader := len(seg.toks) > 0 && (seg.toks[0] == "while" || seg.toks[0] == "until")
	if assoc, ok := s.readAssoc[idx]; ok {
		lines := assoc.lines
		if assoc.producerIdx > 0 {
			outputs, _ := substProducerOutputs(s.segs, assoc.producerIdx, expandVars, ctx, s.evalDepth)
			if len(outputs) == 0 {
				// Producer output is not statically known:
				// the value is unknown, like a file read.
				varAlts := map[string][]string{}
				for _, name := range names {
					varAlts[name] = []string{unknownAlt}
				}
				assign(varAlts, conditional, !conditional)
				return
			}
			lines = readLinesFromOutputs(outputs,
				assoc.allLines || isMapfile || arrayCapture || readHasEmptyDelim(cmd))
			assoc.lines = lines
		}
		if assoc.producerIdx == 0 && !assoc.allLines && !isMapfile && len(lines) > 1 {
			lines = lines[:1]
		}
		if assoc.allLines && len(lines) == 0 {
			return // loop body never runs; variable unchanged
		}
		arrayLines = lines
		if isMapfile {
			arrayLines = assoc.lines
		}
		arrayLiteral = assoc.literal
		if len(names) == 1 && readHasEmptyDelim(cmd) {
			// read -d '' reads the whole input: every field of
			// every line is a possible word of the value.
			varAlts := captureLineVarAlts([]string{strings.Join(assoc.lines, " ")},
				names, expandVars, ctx, assoc.literal, ifsAlts)
			var fields []string
			for _, alt := range varAlts[names[0]] {
				if alt == unknownAlt || alt == overflowAlt {
					fields = append(fields, alt)
				} else {
					fields = append(fields, strings.Fields(alt)...)
				}
			}
			varAlts[names[0]] = fields
			assign(varAlts, condAndOr && !loopHeader, !conditional)
			return
		}
		// A loop-header read is definite inside the body even
		// when the loop itself is conditional (the scope merge
		// unions the pre-loop value afterwards); a direct
		// conditional read may not run at all.
		assign(captureLineVarAlts(lines, names, expandVars, ctx, assoc.literal, ifsAlts),
			condAndOr && !loopHeader, !conditional)
		return
	}
	// The folded command tokens carry a producer herestring
	// word as a synthetic reference (`read a b <<<"$(echo
	// "/tmp $HOME")"`, round 11 P2); the raw segment tokens
	// still hold the bare $. Prefer the folded word.
	word, hasWord := herestringWordIn(cmd)
	if !hasWord {
		word, hasWord = herestringWordIn(seg.toks)
	}
	if hasWord {
		lines := []string{word}
		if strings.Contains(word, "`") || strings.Contains(word, "$(") ||
			strings.Contains(word, "$[") {
			// A producer herestring word (`read a b
			// <<<"`echo "/tmp $HOME"`"`, round 12 P2):
			// the exact producer output is the input
			// line, whitespace included. An unknown
			// producer makes the read unknown, like a
			// file read.
			lines = captureAltsUnsplit(stripSyntacticQuotes(word), expandVars, ctx)
			for _, line := range lines {
				if line == unknownAlt || line == overflowAlt {
					varAlts := map[string][]string{}
					for _, name := range names {
						varAlts[name] = []string{line}
					}
					assign(varAlts, conditional, !conditional)
					return
				}
			}
		}
		arrayLines = lines
		assign(captureLineVarAlts(lines, names, expandVars, ctx, false, ifsAlts),
			condAndOr && !loopHeader, !conditional)
		return
	}
	if outputs, _ := substProducerOutputs(s.segs, idx, expandVars, ctx, s.evalDepth); len(outputs) > 0 &&
		(hasSep(seg.toks, "<") || strings.Contains(strings.Join(seg.toks, " "), "<(")) {
		// read x < <(echo $HOME): statically-known producer.
		lines := readLinesFromOutputs(outputs, isMapfile || arrayCapture)
		arrayLines = lines
		assign(captureLineVarAlts(lines, names, expandVars, ctx, false, ifsAlts),
			condAndOr && !loopHeader, !conditional)
		return
	}
	if hasSep(seg.sepsBefore, "|") && s.prevSeg != nil {
		if outputs := producerOutputs(s.prevSeg.toks, expandVars, ctx); len(outputs) > 0 {
			lines := readLinesFromOutputs(outputs, isMapfile || arrayCapture)
			// Inside a brace group the value is definite for the
			// group body and the scope merge unions it afterwards;
			// a bare pipeline read does not persist in dash, so
			// union with the previous value.
			arrayLines = lines
			assign(captureLineVarAlts(lines, names, expandVars, ctx, false, ifsAlts),
				len(s.scopes) == 0, false)
			return
		}
	}
	varAlts := map[string][]string{}
	for _, name := range names {
		varAlts[name] = []string{unknownAlt}
	}
	assign(varAlts, conditional, !conditional)
}

// applyPrintfFormat applies a printf format to argument texts
// (raw tokens for a producer line, expanded fields for
// printf -v), reusing the format while arguments remain, as
// printf does. Conversions are approximated in the safe
// direction: %s/%b/%q/%c take the argument text, numeric
// conversions take a numeric argument or 0, %% is a literal %.
func applyPrintfFormat(format string, args []string) string {
	return applyPrintfFormatMode(format, args, false)
}

// applyPrintfFormatMode is applyPrintfFormat optionally keeping
// the format's quotes as data: a producer format that is an
// eval-code fragment (`printf '"/tmp $HOME"'`) prints its
// quotes, and stripping them lost the code (round 14 P2).
func applyPrintfFormatMode(format string, args []string, keepQuotes bool) string {
	if !keepQuotes && !codeShapeMatch(format) {
		format = stripSyntacticQuotes(format)
	}
	// An assignment-shaped format (`printf -v c 'x="%s %s"'`)
	// may be building eval code whose quotes are data: keep
	// them in the formatted text so the quote-as-data reading
	// survives capture (round 11 P2).
	var out strings.Builder
	consumed := 0
	for pass := 0; ; pass++ {
		startConsumed := consumed
		converted := false
		for i := 0; i < len(format); i++ {
			c := format[i]
			if c == '\\' && i+1 < len(format) {
				// \n, \t etc. decode to the actual
				// character in the captured value, so an
				// explicit tab/newline IFS splits on it
				// (round 8 P2).
				switch format[i+1] {
				case 't':
					out.WriteByte('\t')
				case 'n':
					out.WriteByte('\n')
				case 'r':
					out.WriteByte('\r')
				case 'v':
					out.WriteByte('\v')
				case 'f':
					out.WriteByte('\f')
				case '\\':
					out.WriteString(`\\`)
				default:
					out.WriteByte(' ')
				}
				i++
				continue
			}
			if c != '%' {
				out.WriteByte(c)
				continue
			}
			j := i + 1
			for j < len(format) && strings.ContainsRune("-+ #0123456789.*", rune(format[j])) {
				j++
			}
			if j >= len(format) {
				out.WriteByte('%')
				break
			}
			conv := format[j]
			if conv == '%' {
				out.WriteByte('%')
				i = j
				continue
			}
			if !strings.ContainsRune("diouxXeEfFgGcsbq", rune(conv)) {
				out.WriteByte('%')
				out.WriteByte(conv)
				i = j
				continue
			}
			converted = true
			arg := ""
			if consumed < len(args) {
				arg = args[consumed]
			}
			consumed++
			switch conv {
			case 's', 'b', 'q':
				out.WriteString(arg)
			case 'c':
				if arg != "" {
					out.WriteByte(arg[0])
				}
			default: // numeric
				if _, err := strconv.ParseFloat(arg, 64); err == nil {
					out.WriteString(arg)
				} else {
					out.WriteByte('0')
				}
			}
			i = j
		}
		if !converted || consumed >= len(args) || consumed == startConsumed {
			break
		}
	}
	return out.String()
}

// markLiteralSpaces wraps spaces that are literal in a shell
// word token (they came from quotes, or the tokenizer would
// have split the word) in quoted-region markers, so field
// splitting does not split on them: printf -v x '%s %s' has a
// two-conversion format, not two words. Spaces inside ${...}
// are expansion-word text and still split.
func markLiteralSpaces(tok string) string {
	if !strings.ContainsAny(tok, " \t") {
		return tok
	}
	var b strings.Builder
	depth := 0
	var quote byte
	for i := 0; i < len(tok); i++ {
		c := tok[i]
		switch {
		case quote != 0:
			b.WriteByte(c)
			if c == quote {
				quote = 0
			}
		case c == '"' || c == '\'':
			quote = c
			b.WriteByte(c)
		case c == '$' && i+1 < len(tok) && tok[i+1] == '{':
			depth++
			b.WriteByte(c)
		case c == '}' && depth > 0:
			depth--
			b.WriteByte(c)
		case (c == ' ' || c == '\t') && depth == 0:
			b.WriteString(quoteMarkStart)
			b.WriteByte(c)
			b.WriteString(quoteMarkEnd)
		default:
			b.WriteByte(c)
		}
	}
	return b.String()
}

// altsCarryIFS reports whether any alternative contains a
// character some IFS alternative would split on.
func altsCarryIFS(alts []string, vars map[string][]string) bool {
	for _, alt := range alts {
		if alt == unknownAlt || alt == overflowAlt {
			continue
		}
		for _, ifs := range ifsAlternatives(vars) {
			if strings.ContainsAny(alt, ifs) {
				return true
			}
		}
	}
	return false
}

// producerSplitFieldLists expands a producer-bearing word with
// each producer span replaced by a synthetic variable holding
// its exact output alternatives, so field splitting follows
// the word's quoting exactly as it does for a variable
// expansion (see wordFieldAlternatives, round 13 P2).
func producerSplitFieldLists(tok string, vars map[string][]string, ctx *checkCtx) [][]string {
	if ctx == nil {
		ctx = newCheckCtx()
	}
	varsCopy := make(map[string][]string, len(vars)+2)
	for k, v := range vars {
		varsCopy[k] = v
	}
	var b strings.Builder
	replaced := 0
	inSingle := false
	producerAlts := func(inner string, backtick bool) []string {
		if ctx.substDepth >= maxSubstDepth {
			return []string{overflowAlt}
		}
		ctx.substDepth++
		defer func() { ctx.substDepth-- }()
		outputs := producerOutputsForSegments(
			splitSegmentInfos(tokenize(inner)), vars, ctx, 0)
		if backtick {
			if protected := protectBackslashes(inner); protected != inner {
				outputs = append(outputs, producerOutputsForSegments(
					splitSegmentInfos(tokenize(protected)), vars, ctx, 0)...)
			}
		}
		return expandedOutputAlts(outputs, vars, ctx)
	}
	for i := 0; i < len(tok); {
		c := tok[i]
		switch {
		case c == '\\' && i+1 < len(tok) && !inSingle:
			b.WriteString(tok[i : i+2])
			i += 2
		case c == '\'':
			inSingle = !inSingle
			b.WriteByte(c)
			i++
		case c == '`' && !inSingle:
			end := -1
			for j := i + 1; j < len(tok); j++ {
				if tok[j] == '`' && !escapedAt(tok, j) {
					end = j
					break
				}
			}
			if end < 0 {
				b.WriteString(tok[i:])
				i = len(tok)
				continue
			}
			replaced++
			synthetic := "__orion_wordproducer" + strconv.Itoa(replaced)
			for {
				if _, taken := varsCopy[synthetic]; !taken {
					break
				}
				replaced++
				synthetic = "__orion_wordproducer" + strconv.Itoa(replaced)
			}
			setVarAlts(varsCopy, synthetic, producerAlts(tok[i+1:end], true))
			b.WriteString("${" + synthetic + "}")
			i = end + 1
		case c == '$' && i+1 < len(tok) && tok[i+1] == '(' && !inSingle &&
			!(i+2 < len(tok) && tok[i+2] == '('):
			width := scanParenGroup(tok[i:])
			if width <= 0 || i+width > len(tok) {
				b.WriteString(tok[i:])
				i = len(tok)
				continue
			}
			replaced++
			synthetic := "__orion_wordproducer" + strconv.Itoa(replaced)
			for {
				if _, taken := varsCopy[synthetic]; !taken {
					break
				}
				replaced++
				synthetic = "__orion_wordproducer" + strconv.Itoa(replaced)
			}
			setVarAlts(varsCopy, synthetic, producerAlts(tok[i+2:i+width-1], false))
			b.WriteString("${" + synthetic + "}")
			i += width
		default:
			b.WriteByte(c)
			i++
		}
	}
	if replaced == 0 {
		return nil
	}
	word := markLiteralSpaces(b.String())
	var lists [][]string
	seen := map[string]bool{}
	unknown := false
	for _, cwd := range ctx.cwds {
		for _, pwd := range ctx.pwdValues(varsCopy, cwd) {
			for _, oldpwd := range ctx.oldPwdValuesFor(varsCopy) {
				fieldLists, failClosed := expandWordFieldLists(word, varsCopy, pwd, oldpwd)
				if failClosed {
					lists = append(lists, []string{overflowAlt})
				}
				if len(fieldLists) == 0 {
					unknown = true
				}
				for _, fields := range fieldLists {
					key := strings.Join(fields, "\x00")
					if !seen[key] {
						seen[key] = true
						lists = append(lists, fields)
					}
				}
			}
		}
	}
	if unknown {
		lists = append(lists, []string{unknownAlt})
	}
	return lists
}

// wordFieldAlternatives expands one word into the field lists it
// can become (quoted: one field; unquoted: word-split fields),
// over every statically-known cwd/$OLDPWD value. An
// unresolvable word is the unknown alternative as one field.
func wordFieldAlternatives(tok string, vars map[string][]string, ctx *checkCtx) [][]string {
	if ctx == nil {
		ctx = newCheckCtx()
	}
	for _, marker := range []string{"$*", "${*}", "$@", "${@}"} {
		if i := strings.Index(tok, marker); i >= 0 && (i == 0 || tok[i-1] != '\\') &&
			strings.Count(tok[:i], "${") <= strings.Count(tok[:i], "}") {
			// printf -v arguments and friends: "$*" is
			// the joined value, "$@" the separate fields.
			return argFieldLists(tok, vars, ctx)
		}
	}
	if strings.Contains(tok, "$(") || strings.Contains(tok, "`") || strings.Contains(tok, "$[") {
		alts := captureAlts(tok, vars, ctx)
		// The alternatives are branches of one word, not a
		// field sequence: recording them as one list made
		// a quoted capture (`a=("`echo "/tmp $HOME"`")`)
		// two elements once $HOME gained its opaque
		// sentinel branch (F04), so a[1] named the second
		// branch and the benign quoted form overblocked
		// (round 13 neighbour). Each branch is a
		// single-field reading; the split reading below
		// adds the unquoted word-split sequences.
		var lists [][]string
		for _, alt := range alts {
			lists = append(lists, []string{alt})
		}
		// An unquoted producer word word-splits its output
		// (`a=(`echo "/tmp $HOME"`)` is two elements,
		// `set -- `echo "/tmp $HOME"`` two positionals):
		// the single-field readings above lost the split
		// when the producer was the whole word, as the
		// $(...) form never does (its element folds to a
		// synthetic variable that splits at expansion).
		// The split reading replaces each producer span
		// with a synthetic variable holding its exact
		// output and expands the word normally, so a
		// quoted producer stays one field and a quoted
		// glued component's whitespace does not split
		// (round 13 P2). Only computed when an alternative
		// carries an IFS character to split on.
		if altsCarryIFS(alts, vars) {
			seen := map[string]bool{}
			for _, fields := range lists {
				seen[strings.Join(fields, "\x00")] = true
			}
			for _, fields := range producerSplitFieldLists(tok, vars, ctx) {
				key := strings.Join(fields, "\x00")
				if !seen[key] {
					seen[key] = true
					lists = append(lists, fields)
				}
			}
		}
		return lists
	}
	var lists [][]string
	seen := map[string]bool{}
	unknown := false
	tok = markLiteralSpaces(tok)
	for _, cwd := range ctx.cwds {
		for _, pwd := range ctx.pwdValues(vars, cwd) {
			for _, oldpwd := range ctx.oldPwdValuesFor(vars) {
				fieldLists, failClosed := expandWordFieldLists(tok, vars, pwd, oldpwd)
				if failClosed {
					// Over-bound expansion of a known word:
					// fail closed instead of dropping fields.
					lists = append(lists, []string{overflowAlt})
				}
				if len(fieldLists) == 0 {
					unknown = true
				}
				for _, fields := range fieldLists {
					key := strings.Join(fields, "\x00")
					if !seen[key] {
						seen[key] = true
						lists = append(lists, fields)
					}
				}
			}
		}
	}
	if unknown {
		lists = append(lists, []string{unknownAlt})
	}
	if len(lists) == 0 {
		lists = [][]string{{unknownAlt}}
	}
	if codeRawShape(tok) {
		// Assignment-shaped word with a quoted right-hand
		// side captured as an argument (printf -v, set --,
		// function call, array element, for list): the
		// quotes may be data in eval code, so the raw word
		// is a further field alternative (round 11 P2).
		lists = append(lists, []string{strings.ReplaceAll(strings.ReplaceAll(tok, quoteMarkStart, ""), quoteMarkEnd, "")})
	}
	if strings.Contains(tok, "\"") {
		// Eval code copied through another variable into
		// an argument (`set -- "$c"`, `for e in "$c"`,
		// `d=("$c")`, a function argument, round 16 P2):
		// the quoted word is one field holding the code
		// text exactly, data quotes included. A copied
		// slash-joined value keeps its split protection
		// the same way.
		for _, alt := range codeCopyAlts(tok, vars, ctx) {
			lists = append(lists, []string{alt})
		}
		for _, alt := range markedCopyAlts(tok, vars, ctx) {
			lists = append(lists, []string{alt})
		}
	}
	return lists
}

// resplitPositionalFields splits one positional value for an
// unquoted $@/$* re-split, returning the dash and bash field
// lists when they differ: bash preserves an empty positional
// and the empty field after a trailing non-whitespace IFS
// delimiter (`set -- "/tmp:" /etc; IFS=:; f $@` is three
// arguments in bash, two in dash), so both indexings are
// possible and both are recorded.
func resplitPositionalFields(v, ifs string) [][]string {
	dash := splitMarkedFields(v, ifs)
	bash := dash
	endsDelim := false
	for i := len(v) - 1; i >= 0; i-- {
		c := v[i]
		if strings.ContainsRune(ifs, rune(c)) && c != ' ' && c != '\t' && c != '\n' {
			endsDelim = true
			break
		}
		if !(strings.ContainsRune(ifs, rune(c)) && (c == ' ' || c == '\t' || c == '\n')) {
			break
		}
	}
	if v == "" {
		bash = []string{""}
	} else if endsDelim {
		bash = append(append([]string{}, dash...), "")
	}
	if strings.Join(dash, "\x00") == strings.Join(bash, "\x00") {
		return [][]string{dash}
	}
	return [][]string{dash, bash}
}

// ifsJoinSeparators returns the possible "$*"/"$@" join
// separators (round 8 P2): the first character of IFS, a space
// when IFS is unset, and no separator when IFS is empty. Bash
// joins "$@" with a space regardless of IFS where dash uses
// the IFS character, so the at form unions both. An unknown or
// conditional IFS contributes the plausible separators.
func ifsJoinSeparators(vars map[string][]string, at bool) []string {
	var seps []string
	if at {
		seps = append(seps, " ")
	}
	alts, ok := rawAlternatives(vars, "IFS")
	if !ok {
		return dedupeAlts(append(seps, " "))
	}
	for _, alt := range alts {
		if alt == unknownAlt || alt == overflowAlt {
			seps = append(seps, " ", ":", "\t", "\n", "/", "")
			continue
		}
		res := expandParamVariants(alt, vars, "", "")
		if res.unknown() || len(res.variants) == 0 {
			seps = append(seps, " ", ":", "\t", "\n", "/", "")
			continue
		}
		for _, v := range res.variants {
			if v.text == "" {
				seps = append(seps, "")
			} else {
				seps = append(seps, string([]rune(v.text)[0]))
			}
		}
	}
	return dedupeAlts(seps)
}

// markSlashJoin protects a value joined with a slash
// separator (`IFS=/; b="${a[*]}"` is /tmp//home/..., round
// 16 P2) from word-splitting at the use site, the way the
// colon/x/dot separators survive: the separator is also the
// path separator, so an unquoted trim/substring use
// (`cat ${b#/tmp/}/...`) split the recovered home path on
// its own slashes and the sensitive operand was lost, where
// every other separator kept it. The quote markers are the
// existing split-protection mechanism; the parameter engine
// strips them for operator matching and re-wraps the result,
// and every other consumer strips them like a quoted span.
// Only the joined alternative is protected — an ordinary
// value under IFS=/ still splits exactly as the shell does.
func markSlashJoin(joined, sep string) string {
	if sep != "/" || joined == "" {
		return joined
	}
	return quoteMarkStart + joined + quoteMarkEnd
}

// joinedPositionalAlts returns the possible joined values of
// the positional parameters ("$*" / "$@", round 8 P2), empty
// fields preserved: `IFS=:; set -- /tmp "" $HOME; y="$*"` is
// /tmp::$HOME, so re-splitting y finds $HOME at $3. No
// recorded positionals is the unknown alternative; a recorded
// empty positional list joins to "".
func joinedPositionalAlts(vars map[string][]string, at bool) []string {
	seqs := positionalSequences(vars)
	if seqs == nil {
		knownEmpty := false
		for _, key := range []string{"@", "*"} {
			if alts, ok := rawAlternatives(vars, key); ok {
				knownEmpty = true
				for _, alt := range alts {
					if alt == unknownAlt || alt == overflowAlt {
						knownEmpty = false
					}
				}
			}
		}
		if !knownEmpty {
			return []string{unknownAlt}
		}
		seqs = [][]string{{}}
	}
	var out []string
	for _, seq := range seqs {
		bad := ""
		for _, field := range seq {
			if field == overflowAlt {
				bad = overflowAlt
			} else if field == unknownAlt && bad == "" {
				bad = unknownAlt
			}
		}
		if bad != "" {
			out = append(out, bad)
			continue
		}
		for _, sep := range ifsJoinSeparators(vars, at) {
			out = append(out, markSlashJoin(strings.Join(seq, sep), sep))
		}
	}
	return dedupeAlts(out)
}

// parseWholeArrayExpansion finds the single whole-array
// expansion ${name[@]} / ${name[*]} in a word, with any
// operator tail (${name[@]:1}, ${name[@]/tmp/etc}): the
// expansion's span, the array name, whether it is the [*]
// form, and the tail. More than one whole-array expansion in
// the word reports not-ok (the generic expansion handles it).
func parseWholeArrayExpansion(arg string) (start, end int, name string, star bool, tail string, ok bool) {
	found := 0
	for i := 0; i+1 < len(arg); i++ {
		if arg[i] != '$' || arg[i+1] != '{' || escapedAt(arg, i) {
			continue
		}
		content, width, scanned := scanBraced(arg[i:])
		if !scanned {
			continue
		}
		n, rest := splitVarName(content)
		if n == "" || !isVarStart(n[0]) || len(rest) < 3 ||
			rest[0] != '[' || (rest[1] != '@' && rest[1] != '*') ||
			rest[2] != ']' {
			continue
		}
		found++
		start, end, name, star, tail = i, i+width, n, rest[1] == '*', rest[3:]
		i += width - 1
	}
	return start, end, name, star, tail, found == 1
}

// arrayElementSequences returns the element value sequences
// a whole-array expansion of name can produce, with the
// element indices of each sequence (a sparse array's slice
// offset counts index values, not positions) and whether
// the keys are associative (iteration order unknown). A
// nameref name resolves to its target array's keys, a scalar
// to one element, an unrecorded name to the unknown
// alternative, and a possibly-empty array also to the empty
// sequence.
func arrayElementSequences(name string, vars map[string][]string, ctx *checkCtx) (seqs [][]string, indicesList [][]int, assoc bool) {
	keys := arrayElementKeys(vars, name)
	if len(keys) == 0 {
		keys = arrayAllElementKeys(vars, name)
		assoc = len(keys) > 0
	}
	var elementAlts [][]string
	var indices []int
	emptyPossible := false
	if marker, ok := rawAlternatives(vars, emptyArrayMarker(name)); ok {
		definite, possible := true, false
		for _, alt := range marker {
			if alt == "1" {
				possible = true
			} else {
				definite = false
			}
		}
		if definite && possible {
			keys = nil
			assoc = false
		}
		emptyPossible = possible && !definite
	}
	for _, key := range keys {
		alts, _ := rawAlternatives(vars, key)
		elementAlts = append(elementAlts, alts)
		idx := len(indices)
		if !assoc {
			if n, err := strconv.Atoi(key[len(name)+1 : len(key)-1]); err == nil {
				idx = n
			}
		}
		indices = append(indices, idx)
	}
	if len(elementAlts) == 0 && !emptyPossible {
		alts, recorded := rawAlternatives(vars, name)
		if !recorded {
			if name == "HOME" || name == "PWD" || name == "OLDPWD" {
				// A shell-maintained scalar is a
				// one-element array for ${name[@]}.
				elementAlts = [][]string{captureAltsUnsplit("$"+name, vars, ctx)}
				indices = []int{0}
			} else {
				return [][]string{{unknownAlt}}, [][]int{{0}}, false
			}
		}
		for _, alt := range alts {
			if strings.HasPrefix(alt, "$") {
				target := strings.TrimSuffix(strings.TrimPrefix(
					strings.TrimPrefix(alt, "${"), "$"), "}")
				if isVarName(target) && target != name {
					if tkeys := arrayElementKeys(vars, target); len(tkeys) > 0 {
						for _, key := range tkeys {
							talts, _ := rawAlternatives(vars, key)
							elementAlts = append(elementAlts, talts)
							idx := len(indices)
							if n, err := strconv.Atoi(key[len(target)+1 : len(key)-1]); err == nil {
								idx = n
							}
							indices = append(indices, idx)
						}
						break
					}
					if tkeys := arrayAllElementKeys(vars, target); len(tkeys) > 0 {
						assoc = true
						for _, key := range tkeys {
							talts, _ := rawAlternatives(vars, key)
							elementAlts = append(elementAlts, talts)
							indices = append(indices, len(indices))
						}
						break
					}
				}
			}
		}
		if len(elementAlts) == 0 {
			elementAlts = [][]string{alts}
			indices = []int{0}
		}
	}
	// Element value sequences: each element's alternatives
	// expanded (an element holding $HOME copies as the home
	// directory), bounded like the other unions.
	seqs = [][]string{{}}
	for _, alts := range elementAlts {
		var values []string
		for _, alt := range alts {
			if alt == unknownAlt || alt == overflowAlt {
				values = append(values, alt)
			} else {
				values = append(values, captureAltsUnsplit(alt, vars, ctx)...)
			}
		}
		var next [][]string
		for _, seq := range seqs {
			for _, v := range values {
				next = append(next, append(append([]string{}, seq...), v))
				if len(next) > maxUnionAlts {
					return [][]string{{overflowAlt}}, [][]int{{0}}, false
				}
			}
		}
		seqs = next
	}
	for range seqs {
		indicesList = append(indicesList, indices)
	}
	if emptyPossible {
		seqs = append(seqs, []string{})
		indicesList = append(indicesList, nil)
	}
	return seqs, indicesList, assoc
}

// arithIncDecTransform rewrites the value semantics of
// increment/decrement and whole-expression assignment
// operators in an arithmetic expression so the plain
// evaluator can resolve them (round 20 P2): prefix `++i`
// is i+1 (the bare-name substitution used to turn it into
// `++(0)`, which the evaluator read as unary pluses and
// resolved to the pre-increment index), postfix `i++` is
// i, and `i+=1` / `i=1` are the assigned value. The side
// effect on the variable is recorded separately by
// recordArithSideEffects.
var arithPrefixIncRe = regexp.MustCompile(`(\+\+|--)\s*([A-Za-z_][A-Za-z0-9_]*)`)
var arithPostfixIncRe = regexp.MustCompile(`([A-Za-z_][A-Za-z0-9_]*)\s*(\+\+|--)`)
var arithAssignRe = regexp.MustCompile(`(?s)^([A-Za-z_][A-Za-z0-9_]*)\s*(\+|-|\*|/|%|<<|>>|&|\||\^)?=(.+)$`)

func arithIncDecTransform(expr string) string {
	expr = strings.TrimSpace(expr)
	if m := arithAssignRe.FindStringSubmatch(expr); m != nil && !strings.HasPrefix(m[3], "=") {
		rhs := arithIncDecTransform(m[3])
		if m[2] == "" {
			return "(" + rhs + ")"
		}
		return "((" + m[1] + ")" + m[2] + "(" + rhs + "))"
	}
	// Prefix form, skipping a `++`/`--` that belongs to a
	// preceding operand (`i+++j` is `i++ + j` in bash).
	var b strings.Builder
	last := 0
	for _, loc := range arithPrefixIncRe.FindAllStringSubmatchIndex(expr, -1) {
		if loc[0] > 0 {
			prev := expr[loc[0]-1]
			if prev == '+' || prev == '-' || prev == ')' || prev == ']' ||
				isVarNameChar(prev) {
				continue
			}
		}
		op := expr[loc[2]:loc[3]]
		name := expr[loc[4]:loc[5]]
		b.WriteString(expr[last:loc[0]])
		if op == "++" {
			b.WriteString("((" + name + ")+1)")
		} else {
			b.WriteString("((" + name + ")-1)")
		}
		last = loc[1]
	}
	b.WriteString(expr[last:])
	expr = b.String()
	// Postfix form; `$i++` is a bash syntax error (the
	// expansion happens first), so leave it unresolved.
	b.Reset()
	last = 0
	for _, loc := range arithPostfixIncRe.FindAllStringSubmatchIndex(expr, -1) {
		if loc[0] > 0 && expr[loc[0]-1] == '$' {
			continue
		}
		b.WriteString(expr[last:loc[0]])
		b.WriteString("(" + expr[loc[2]:loc[3]] + ")")
		last = loc[1]
	}
	b.WriteString(expr[last:])
	return b.String()
}

// hasArithSideEffectPattern reports whether s may contain
// an arithmetic inc/dec or compound assignment whose side
// effect a sequential expansion must observe.
func hasArithSideEffectPattern(s string) bool {
	for _, pat := range []string{"++", "--", "+=", "-=", "*=", "/=", "%=", "&=", "|=", "^=", "<<=", ">>="} {
		if strings.Contains(s, pat) {
			return true
		}
	}
	return false
}

// isAssocArray reports whether name's recorded elements
// make it an associative array (its subscript is a string,
// not arithmetic).
func isAssocArray(name string, vars map[string][]string) bool {
	assoc, indexed := false, false
	for _, key := range arrayAllElementKeys(vars, name) {
		inner := key[len(name)+1 : len(key)-1]
		if _, err := strconv.Atoi(inner); err != nil {
			assoc = true
		} else {
			indexed = true
		}
	}
	return assoc && !indexed
}

// applyArithDelta records name += delta (an inc/dec side
// effect) when name's recorded alternatives are numeric;
// an unrecorded name stays unknown, a non-numeric one
// unions unknown. A nameref-encoded name (stored as the
// exact reference $target) applies to its target. In a
// conditional segment the pre-value stays possible.
func applyArithDelta(vars map[string][]string, key string, delta int, conditional bool) {
	for depth := 0; depth < 16 && !strings.Contains(key, "["); depth++ {
		alts, recorded := rawAlternatives(vars, key)
		if !recorded || len(alts) != 1 {
			break
		}
		target, exact := exactVarRef(alts[0])
		if !exact || target == key {
			break
		}
		key = target
	}
	alts, recorded := rawAlternatives(vars, key)
	if !recorded {
		return
	}
	var next []string
	for _, alt := range alts {
		n, err := strconv.Atoi(strings.TrimSpace(alt))
		if err != nil {
			unionVarAlts(vars, key, []string{unknownAlt})
			return
		}
		next = append(next, strconv.Itoa(n+delta))
	}
	if conditional {
		unionVarAlts(vars, key, next)
	} else {
		setVarAlts(vars, key, next)
	}
}

// applyArithAssign records an arithmetic assignment
// (`i+=1`, `i=2`) side effect: the assigned value when it
// resolves statically, unknown otherwise.
func applyArithAssign(vars map[string][]string, key, valueExpr string, conditional bool) {
	for depth := 0; depth < 16 && !strings.Contains(key, "["); depth++ {
		alts, recorded := rawAlternatives(vars, key)
		if !recorded || len(alts) != 1 {
			break
		}
		target, exact := exactVarRef(alts[0])
		if !exact || target == key {
			break
		}
		key = target
	}
	if _, recorded := rawAlternatives(vars, key); !recorded {
		return
	}
	values, resolved := arithAlternatives(valueExpr, vars)
	if !resolved {
		unionVarAlts(vars, key, []string{unknownAlt})
		return
	}
	var next []string
	for _, v := range values {
		next = append(next, strconv.Itoa(v))
	}
	if conditional {
		unionVarAlts(vars, key, next)
	} else {
		setVarAlts(vars, key, next)
	}
}

// recordArithSideEffects records the variable side effects
// of one arithmetic expression (an element subscript, a
// slice offset/length, a $((...)) body): prefix/postfix
// ++/-- and assignment operators, in order, so a later use
// of the variable resolves against the updated value
// (`d=(x c); i=0; e="${d[i++]}"; f="${!d[i]}"`, round 20
// P2). Nested ${...} and $(...) spans are skipped: their
// own side effects are recorded by the caller's recursion.
func recordArithSideEffects(expr string, vars map[string][]string, conditional bool) {
	applyTo := func(name, sub string, hasSub bool, delta int, valueExpr string, isAssign bool) {
		keys := []string{name}
		cond := conditional
		if hasSub {
			_, resolvedKeys, _ := resolveElementAlts(name, sub, vars, 0)
			if len(resolvedKeys) > 0 {
				keys = resolvedKeys
			} else {
				keys = []string{name + "[" + sub + "]"}
			}
			if len(keys) > 1 {
				cond = true
			}
		}
		for _, key := range keys {
			if isAssign {
				applyArithAssign(vars, key, valueExpr, cond)
			} else {
				applyArithDelta(vars, key, delta, cond)
			}
		}
	}
	// parseTarget parses `name` or `name[sub]` at pos,
	// returning the name, subscript and end position.
	parseTarget := func(pos int) (string, string, bool, int, bool) {
		if pos >= len(expr) || !isVarStart(expr[pos]) {
			return "", "", false, pos, false
		}
		j := pos + 1
		for j < len(expr) && isVarNameChar(expr[j]) {
			j++
		}
		name := expr[pos:j]
		k := j
		for k < len(expr) && (expr[k] == ' ' || expr[k] == '\t') {
			k++
		}
		if k < len(expr) && expr[k] == '[' {
			if sub, rest, ok := scanSubscript(expr[k:]); ok {
				return name, sub, true, len(expr) - len(rest), true
			}
		}
		return name, "", false, j, true
	}
	for i := 0; i < len(expr); {
		c := expr[i]
		switch {
		case c == '\'' || c == '"':
			end := strings.IndexByte(expr[i+1:], c)
			if end < 0 {
				return
			}
			i += end + 2
		case c == '$' && i+1 < len(expr) && expr[i+1] == '{':
			if _, width, ok := scanBraced(expr[i:]); ok {
				i += width
			} else {
				return
			}
		case c == '$' && i+1 < len(expr) && expr[i+1] == '(':
			i += scanParenGroup(expr[i:])
		case (c == '+' || c == '-') && i+1 < len(expr) && expr[i+1] == c:
			// Prefix inc/dec, unless it belongs to a
			// preceding operand (`i+++j`).
			prevOK := i == 0 || !(expr[i-1] == '+' || expr[i-1] == '-' ||
				expr[i-1] == ')' || expr[i-1] == ']' || isVarNameChar(expr[i-1]))
			j := i + 2
			for j < len(expr) && (expr[j] == ' ' || expr[j] == '\t') {
				j++
			}
			if name, sub, hasSub, end, ok := parseTarget(j); ok && prevOK {
				delta := 1
				if c == '-' {
					delta = -1
				}
				applyTo(name, sub, hasSub, delta, "", false)
				i = end
			} else {
				i += 2
			}
		case isVarStart(c):
			name, sub, hasSub, end, _ := parseTarget(i)
			j := end
			for j < len(expr) && (expr[j] == ' ' || expr[j] == '\t') {
				j++
			}
			switch {
			case j+1 < len(expr) && (expr[j] == '+' || expr[j] == '-') && expr[j+1] == expr[j]:
				delta := 1
				if expr[j] == '-' {
					delta = -1
				}
				applyTo(name, sub, hasSub, delta, "", false)
				i = j + 2
			default:
				// Assignment operator: `=`, `+=`, ...,
				// but not a comparison (`==`, `<=`).
				op := ""
				opEnd := j
				for _, cand := range []string{"<<=", ">>=", "+=", "-=", "*=", "/=", "%=", "&=", "|=", "^=", "="} {
					if strings.HasPrefix(expr[j:], cand) {
						op, opEnd = cand, j+len(cand)
						break
					}
				}
				if op == "" || (op == "=" && opEnd < len(expr) && expr[opEnd] == '=') {
					i = end
					continue
				}
				// The right-hand side runs to a
				// top-level comma or an unmatched
				// closing paren.
				rhsEnd, depth := opEnd, 0
				for rhsEnd < len(expr) {
					switch expr[rhsEnd] {
					case '(':
						depth++
					case ')':
						if depth == 0 {
							goto rhsDone
						}
						depth--
					case ',':
						if depth == 0 {
							goto rhsDone
						}
					}
					rhsEnd++
				}
			rhsDone:
				rhs := strings.TrimSpace(expr[opEnd:rhsEnd])
				valueExpr := rhs
				if op != "=" {
					valueExpr = name + strings.TrimSuffix(op, "=") + "(" + rhs + ")"
					if hasSub {
						valueExpr = "(" + rhs + ")"
					}
				}
				applyTo(name, sub, hasSub, 0, valueExpr, true)
				i = opEnd // scan the rhs for its own side effects
			}
		default:
			i++
		}
	}
}

// recordArithExpr records one arithmetic expression's side
// effects, honouring `&&`/`||` short-circuit reachability: a
// side effect after a provably-false `&&` (or provably-true
// `||`) never runs and is not recorded (`((0 && (i+=1)))`
// stays precise), one after an unresolvable left side unions
// with the pre-value, and one after a provably-reached left
// side records definite (`(( (i-=1) && 1 ))`, round 22 P2).
func recordArithExpr(expr string, vars map[string][]string, conditional bool) {
	leaves, ops := splitArithLogical(expr)
	if len(leaves) == 1 {
		recordArithSideEffects(expr, vars, conditional)
		return
	}
	// state: 0 definite, 1 maybe, 2 never.
	state := 0
	if conditional {
		state = 1
	}
	for i, leaf := range leaves {
		if state == 2 {
			return
		}
		vals, resolved := arithAlternatives(leaf, vars)
		recordArithExpr(leaf, vars, state == 1)
		if i >= len(ops) {
			return
		}
		allZero, allNonZero := resolved && len(vals) > 0, resolved && len(vals) > 0
		for _, v := range vals {
			if v == 0 {
				allNonZero = false
			} else {
				allZero = false
			}
		}
		switch {
		case ops[i] == "&&" && allZero, ops[i] == "||" && allNonZero:
			state = 2
		case ops[i] == "&&" && allNonZero, ops[i] == "||" && allZero:
			// Reached for certain: state unchanged.
		default:
			state = 1
		}
	}
}

// splitArithLogical splits an arithmetic expression at its
// top-level `&&`/`||` operators, stripping one balanced
// outer paren pair first so `(( (0 && (i+=1)) ))` splits
// too. Nested substitutions and braced expansions are
// skipped whole.
func splitArithLogical(expr string) (leaves, ops []string) {
	expr = strings.TrimSpace(expr)
	if len(expr) >= 2 && expr[0] == '(' && expr[len(expr)-1] == ')' {
		depth := 0
		outer := true
		for i := 0; i < len(expr); i++ {
			switch expr[i] {
			case '(':
				depth++
			case ')':
				depth--
				if depth == 0 && i != len(expr)-1 {
					outer = false
				}
			}
		}
		if outer && depth == 0 {
			return splitArithLogical(expr[1 : len(expr)-1])
		}
	}
	depth := 0
	start := 0
	for i := 0; i < len(expr); i++ {
		switch {
		case expr[i] == '\'' || expr[i] == '"':
			if end := strings.IndexByte(expr[i+1:], expr[i]); end >= 0 {
				i += end + 1
			}
		case expr[i] == '$' && i+1 < len(expr) && expr[i+1] == '{':
			if _, width, ok := scanBraced(expr[i:]); ok {
				i += width - 1
			}
		case expr[i] == '$' && i+1 < len(expr) && expr[i+1] == '(':
			i += scanParenGroup(expr[i:]) - 1
		case expr[i] == '(' || expr[i] == '[':
			depth++
		case expr[i] == ')' || expr[i] == ']':
			depth--
		case depth == 0 && i+1 < len(expr) &&
			(expr[i:i+2] == "&&" || expr[i:i+2] == "||"):
			leaves = append(leaves, expr[start:i])
			ops = append(ops, expr[i:i+2])
			i++
			start = i + 1
		}
	}
	if len(ops) == 0 {
		return []string{expr}, nil
	}
	return append(leaves, expr[start:]), ops
}

// applyBracedArithSideEffects records the arithmetic side
// effects in a braced expansion's subscript and slice
// offset/length (`${d[++i]}`, `${c: ++i}`).
func applyBracedArithSideEffects(content string, vars map[string][]string, conditional bool) {
	rest := strings.TrimPrefix(content, "!")
	name, tail := splitVarName(rest)
	if name == "" || !isVarStart(name[0]) {
		return
	}
	if strings.HasPrefix(tail, "[") {
		sub, restTail, ok := scanSubscript(tail)
		if !ok {
			return
		}
		if sub != "@" && sub != "*" && !isAssocArray(name, vars) {
			recordArithSideEffects(sub, vars, conditional)
		}
		tail = restTail
	}
	if isArraySliceTail(tail) {
		for _, part := range splitTopLevel(tail[1:], ':') {
			recordArithSideEffects(part, vars, conditional)
		}
	}
}

// recordTokArithSideEffects records every arithmetic side
// effect in one word: braced subscript/slice forms and
// $((...)) bodies, nested forms unioned (an operator word
// may not expand). Used for sequential expansion of a
// word list, where a later word must see an earlier word's
// increment (`set -- "${d[i++]}" "${!d[i]}"`).
func recordTokArithSideEffects(tok string, vars map[string][]string, conditional bool) {
	inDouble := false
	for i := 0; i < len(tok); i++ {
		switch {
		case tok[i] == '\\':
			i++
			continue
		case tok[i] == '\'' && !inDouble:
			i = skipSingleQuotedSpan(tok, i) - 1
			continue
		case tok[i] == '"':
			inDouble = !inDouble
			continue
		}
		if i+1 >= len(tok) || tok[i] != '$' {
			continue
		}
		switch tok[i+1] {
		case '{':
			content, width, ok := scanBraced(tok[i:])
			if !ok {
				return
			}
			applyBracedArithSideEffects(content, vars, conditional)
			recordTokArithSideEffects(content, vars, true)
			i += width - 1
		case '(':
			if i+2 < len(tok) && tok[i+2] == '(' {
				width := scanParenGroup(tok[i:])
				if width >= 5 && i+width <= len(tok) {
					recordArithSideEffects(tok[i+3:i+width-2], vars, conditional)
				}
				i += width - 1
			}
		case '[':
			if end := strings.IndexByte(tok[i:], ']'); end > 2 {
				recordArithSideEffects(tok[i+2:i+end], vars, conditional)
				i += end
			}
		}
	}
}

// arithAlternatives evaluates an arithmetic expression (a
// slice offset/length: literals, operators, $var and bare
// names recorded with numeric values) to its possible
// values. Not-ok when it cannot be resolved statically.
func arithAlternatives(expr string, vars map[string][]string) ([]int, bool) {
	res := expandParamVariants(strings.TrimSpace(expr), vars, "", "")
	if res.unknown() || res.failClosed || len(res.variants) == 0 {
		return nil, false
	}
	var out []int
	for _, v := range res.variants {
		text := arithIncDecTransform(v.text)
		// Bare names in arithmetic refer to variables;
		// each recorded alternative is a branch.
		exprs := []string{text}
		for {
			var next []string
			changed := false
			for _, e := range exprs {
				loc := regexp.MustCompile(`[A-Za-z_][A-Za-z0-9_]*`).FindStringIndex(e)
				if loc == nil {
					next = append(next, e)
					continue
				}
				changed = true
				alts, ok := rawAlternatives(vars, e[loc[0]:loc[1]])
				if !ok {
					return nil, false
				}
				for _, alt := range alts {
					if _, err := strconv.Atoi(strings.TrimSpace(alt)); err != nil {
						return nil, false
					}
					next = append(next, e[:loc[0]]+"("+alt+")"+e[loc[1]:])
					if len(next) > maxUnionAlts {
						return nil, false
					}
				}
			}
			exprs = next
			if !changed {
				break
			}
		}
		for _, e := range exprs {
			n, ok := evalArrayArithmetic(e)
			if !ok {
				return nil, false
			}
			out = append(out, n)
		}
	}
	seen := map[int]bool{}
	var deduped []int
	for _, n := range out {
		if !seen[n] {
			seen[n] = true
			deduped = append(deduped, n)
		}
	}
	return deduped, len(deduped) > 0
}

// isArraySliceTail reports whether an operator tail on a
// whole-array expansion is a slice (:offset[:length], with
// a space before a negative offset) rather than a default /
// alternate / error operator (:-, :=, :+, :?).
func isArraySliceTail(tail string) bool {
	if !strings.HasPrefix(tail, ":") {
		return false
	}
	for _, op := range []string{":-", ":=", ":+", ":?"} {
		if strings.HasPrefix(tail, op) {
			return false
		}
	}
	return true
}

// sliceArraySequences applies a slice tail to element
// sequences. For an indexed array the offset counts index
// values (a sparse [2]=/tmp [5]=$HOME sliced at 3 keeps
// only $HOME; a negative offset counts back from past the
// largest index) and the length caps the element count.
// Associative iteration order is unknown and its offset is
// positional from 1, so every ordered subsequence of the
// resulting count is a possible sequence (bounded).
func sliceArraySequences(seqs [][]string, indicesList [][]int, assoc bool, tail string, vars map[string][]string) [][]string {
	parts := splitTopLevel(tail[1:], ':')
	if len(parts) > 2 {
		return [][]string{{overflowAlt}}
	}
	offsets, ok := arithAlternatives(parts[0], vars)
	if !ok {
		return [][]string{{overflowAlt}}
	}
	lengths := []int{-1}
	if len(parts) == 2 {
		lengths, ok = arithAlternatives(parts[1], vars)
		if !ok {
			return [][]string{{overflowAlt}}
		}
		for _, n := range lengths {
			if n < 0 {
				// Bash errors on a negative array-slice
				// length; a known array's malformed
				// expansion fails closed.
				return [][]string{{overflowAlt}}
			}
		}
	}
	var out [][]string
	seen := map[string]bool{}
	add := func(seq []string) bool {
		key := strings.Join(seq, "\x00")
		if !seen[key] {
			seen[key] = true
			out = append(out, seq)
		}
		return len(out) <= maxUnionAlts
	}
	for si, seq := range seqs {
		if len(seq) == 1 && (seq[0] == unknownAlt || seq[0] == overflowAlt) {
			if !add(seq) {
				return [][]string{{overflowAlt}}
			}
			continue
		}
		indices := indicesList[si]
		for _, offset := range offsets {
			for _, length := range lengths {
				if assoc {
					start := offset - 1
					if offset < 0 {
						start = len(seq) + offset
					}
					if start < 0 {
						start = 0
					}
					count := len(seq) - start
					if count < 0 {
						count = 0
					}
					if length >= 0 && length < count {
						count = length
					}
					if !addOrderedSubsequences(seq, count, add) {
						return [][]string{{overflowAlt}}
					}
					continue
				}
				start := offset
				if offset < 0 {
					maxIndex := -1
					if len(indices) > 0 {
						maxIndex = indices[len(indices)-1]
					}
					start = maxIndex + 1 + offset
				}
				var kept []string
				for i, v := range seq {
					if i < len(indices) && indices[i] >= start {
						kept = append(kept, v)
					}
				}
				if length >= 0 && length < len(kept) {
					kept = kept[:length]
				}
				if !add(kept) {
					return [][]string{{overflowAlt}}
				}
			}
		}
	}
	if len(out) == 0 {
		out = [][]string{{}}
	}
	return out
}

// addOrderedSubsequences adds every ordered subsequence of
// seq with count elements (associative-array slice order),
// reporting false past the union bound.
func addOrderedSubsequences(seq []string, count int, add func([]string) bool) bool {
	if count == 0 {
		return add([]string{})
	}
	var rec func(cur []string, used []bool) bool
	rec = func(cur []string, used []bool) bool {
		if len(cur) == count {
			return add(append([]string(nil), cur...))
		}
		for i, v := range seq {
			if used[i] {
				continue
			}
			used[i] = true
			if !rec(append(cur, v), used) {
				return false
			}
			used[i] = false
		}
		return true
	}
	return rec(nil, make([]bool, len(seq)))
}

// transformArraySequences applies an operator tail to
// whole-array element sequences: a slice selects a
// subsequence, substitution/trim/case/transform apply per
// element, and the default/alternate operators test the
// array as a whole (bash: ${a[@]:-word} is the elements,
// or the single word when the array is empty or one empty
// element; ${a[@]:+word} is the single word or nothing).
func transformArraySequences(seqs [][]string, indicesList [][]int, assoc bool, tail string, vars map[string][]string, ctx *checkCtx) [][]string {
	if tail == "" {
		return seqs
	}
	if isArraySliceTail(tail) {
		return sliceArraySequences(seqs, indicesList, assoc, tail, vars)
	}
	for _, op := range []string{":-", ":=", ":+", ":?", "-", "=", "+", "?"} {
		if !strings.HasPrefix(tail, op) {
			continue
		}
		word := tail[len(op):]
		var out [][]string
		seen := map[string]bool{}
		add := func(seq []string) bool {
			key := strings.Join(seq, "\x00")
			if !seen[key] {
				seen[key] = true
				out = append(out, seq)
			}
			return len(out) <= maxUnionAlts
		}
		for _, seq := range seqs {
			unknown := len(seq) == 1 &&
				(seq[0] == unknownAlt || seq[0] == overflowAlt)
			nullish := len(seq) == 0 || len(seq) == 1 && seq[0] == ""
			switch op {
			case ":?", "?":
				if !add(seq) {
					return [][]string{{overflowAlt}}
				}
			case ":+", "+":
				if unknown || !nullish {
					for _, w := range captureAltsUnsplit(word, vars, ctx) {
						if !add([]string{w}) {
							return [][]string{{overflowAlt}}
						}
					}
				}
				if unknown || nullish {
					empty := []string{}
					if len(seq) == 1 {
						empty = []string{""}
					}
					if !add(empty) {
						return [][]string{{overflowAlt}}
					}
				}
			default: // :-, -, :=, =
				if unknown || !nullish {
					if !add(seq) {
						return [][]string{{overflowAlt}}
					}
				}
				if unknown || nullish {
					for _, w := range captureAltsUnsplit(word, vars, ctx) {
						if !add([]string{w}) {
							return [][]string{{overflowAlt}}
						}
					}
				}
			}
		}
		if len(out) == 0 {
			out = [][]string{{}}
		}
		return out
	}
	// Per-element operators (/pat/repl, #pat, %pat, ^^, ,,,
	// @Q): apply the scalar operator to each element through
	// a synthetic variable holding just that element, so the
	// sequence and indices survive (round 15 P2).
	var out [][]string
	for _, seq := range seqs {
		lists := [][]string{{}}
		for _, elem := range seq {
			var values []string
			if elem == unknownAlt || elem == overflowAlt {
				values = []string{elem}
			} else {
				varsCopy := make(map[string][]string, len(vars)+1)
				for k, v := range vars {
					varsCopy[k] = v
				}
				varsCopy["__orion_elem"] = []string{elem}
				res := expandParamVariants("${__orion_elem"+tail+"}", varsCopy, "", "")
				if res.failClosed {
					values = append(values, overflowAlt)
				}
				if res.unknown() {
					values = append(values, unknownAlt)
				}
				for _, v := range res.variants {
					values = append(values, v.text)
				}
				if len(values) == 0 {
					values = []string{unknownAlt}
				}
			}
			var next [][]string
			for _, list := range lists {
				for _, v := range values {
					next = append(next, append(append([]string{}, list...), v))
					if len(next) > maxUnionAlts {
						return [][]string{{overflowAlt}}
					}
				}
			}
			lists = next
		}
		out = append(out, lists...)
		if len(out) > maxUnionAlts {
			return [][]string{{overflowAlt}}
		}
	}
	if len(out) == 0 {
		out = [][]string{{}}
	}
	return out
}

// joinedArrayAlts returns the scalar joined values of a
// whole-array expansion in an assignment right-hand side
// (round 15 P2): b="${a[*]}" joins with the first IFS
// character, b="${a[@]}" with a space, and an operator form
// (${a[@]:0}, ${a[@]/tmp/etc}) joins with the IFS
// character again (bash-verified). Materializing the join
// at assignment time is what lets a later re-split index
// the fields, like the positional "$*"/"$@" join.
func joinedArrayAlts(name string, star bool, tail string, vars map[string][]string, ctx *checkCtx) []string {
	seqs, indicesList, assoc := arrayElementSequences(name, vars, ctx)
	seqs = transformArraySequences(seqs, indicesList, assoc, tail, vars, ctx)
	seps := []string{" "}
	if star || tail != "" && !strings.HasPrefix(tail, ":-") &&
		!strings.HasPrefix(tail, ":+") && !strings.HasPrefix(tail, "-") &&
		!strings.HasPrefix(tail, "+") {
		seps = ifsJoinSeparators(vars, false)
	}
	var out []string
	for _, seq := range seqs {
		bad := ""
		for _, field := range seq {
			if field == overflowAlt {
				bad = overflowAlt
			} else if field == unknownAlt && bad == "" {
				bad = unknownAlt
			}
		}
		if bad != "" {
			out = append(out, bad)
			continue
		}
		for _, sep := range seps {
			out = append(out, markSlashJoin(strings.Join(seq, sep), sep))
		}
	}
	if len(out) == 0 {
		out = []string{""}
	}
	return dedupeAlts(out)
}

// wholeArrayFieldLists expands a word containing a whole-array
// expansion into the field lists it can become, preserving
// the elements as a sequence: `b=("${a[@]}")` copies a's
// elements to successive indices of b, quoted "${a[*]}"
// joins them into one field, and the unquoted forms
// word-split each element. The generic expansion flattened
// the array name's union into alternative single fields, so
// the copy's index 1 never held a's index 1 (round 14 P2).
// An operator tail transforms the sequence first: a slice
// (${a[@]:1}) selects a subsequence and a substitution
// (${a[@]/tmp/etc}) rewrites each element (round 15 P2).
// Nil when the word has no (single) whole-array expansion.
func wholeArrayFieldLists(arg string, vars map[string][]string, ctx *checkCtx) [][]string {
	start, end, name, star, tail, ok := parseWholeArrayExpansion(arg)
	if !ok {
		return nil
	}
	prefix, suffix := arg[:start], arg[end:]
	if strings.Count(prefix, "${") > strings.Count(prefix, "}") ||
		strings.Contains(prefix, "`") || strings.Contains(suffix, "`") {
		return nil // inside an expansion word or producer
	}
	quoted := strings.Contains(prefix, "\"") && strings.Contains(suffix, "\"")
	seqs, indicesList, assoc := arrayElementSequences(name, vars, ctx)
	seqs = transformArraySequences(seqs, indicesList, assoc, tail, vars, ctx)
	pres := captureAltsUnsplit(stripSyntacticQuotes(prefix), vars, ctx)
	sufs := captureAltsUnsplit(stripSyntacticQuotes(suffix), vars, ctx)
	var out [][]string
	seen := map[string]bool{}
	add := func(fields []string) {
		key := strings.Join(fields, "\x00")
		if !seen[key] {
			seen[key] = true
			out = append(out, fields)
		}
	}
	for _, seq := range seqs {
		for _, pre := range pres {
			for _, suf := range sufs {
				switch {
				case quoted && star:
					for _, sep := range ifsJoinSeparators(vars, false) {
						joined := strings.Join(seq, sep)
						if pre == "" && suf == "" {
							joined = markSlashJoin(joined, sep)
						}
						add([]string{pre + joined + suf})
					}
				case quoted:
					if len(seq) == 0 {
						add([]string{pre + suf})
						continue
					}
					fields := append([]string(nil), seq...)
					fields[0] = pre + fields[0]
					fields[len(fields)-1] += suf
					add(fields)
				default:
					for _, ifs := range ifsAlternatives(vars) {
						lists := [][]string{{}}
						for _, v := range seq {
							var next [][]string
							for _, fields := range lists {
								for _, part := range resplitPositionalFields(v, ifs) {
									next = append(next,
										append(append([]string{}, fields...), part...))
								}
							}
							lists = next
							if len(lists) > maxUnionAlts {
								return [][]string{{overflowAlt}}
							}
						}
						for _, fields := range lists {
							var kept []string
							for _, f := range fields {
								if f != "" {
									kept = append(kept, f)
								}
							}
							if len(kept) == 0 {
								if pre+suf != "" {
									add([]string{pre + suf})
								} else {
									add([]string{})
								}
								continue
							}
							kept[0] = pre + kept[0]
							kept[len(kept)-1] += suf
							add(kept)
						}
					}
				}
				if len(out) > maxUnionAlts {
					return [][]string{{overflowAlt}}
				}
			}
		}
	}
	if len(out) == 0 {
		out = [][]string{{unknownAlt}}
	}
	return out
}

// argFieldLists expands one argument word into the field lists
// it can become, with $@/$* resolved against the recorded
// positional parameters as a sequence (one field per positional)
// instead of flattened alternatives: `set -- $@` after
// `set -- /tmp $HOME` makes $2 $HOME again, and an embedded
// `pre$@` joins the prefix to the first positional only.
func argFieldLists(arg string, vars map[string][]string, ctx *checkCtx) [][]string {
	if arg == "" {
		// An empty token is a quoted empty word ('' or ""):
		// one empty field, unlike an empty unquoted expansion.
		return [][]string{{""}}
	}
	quoted := strings.HasPrefix(arg, "\"") && strings.HasSuffix(arg, "\"") && len(arg) >= 2
	inner := arg
	if quoted {
		inner = arg[1 : len(arg)-1]
	}
	switch inner {
	case "$@", "${@}":
		seqs := positionalSequences(vars)
		if len(seqs) == 0 {
			return [][]string{{unknownAlt}}
		}
		if quoted {
			return seqs
		}
		// Unquoted $@ word-splits each positional (dash
		// drops empty ones, bash preserves them: both
		// indexings are recorded, round 7).
		var out [][]string
		for _, ifs := range ifsAlternatives(vars) {
			for _, seq := range seqs {
				lists := [][]string{{}}
				for _, v := range seq {
					var next [][]string
					for _, fields := range lists {
						for _, part := range resplitPositionalFields(v, ifs) {
							next = append(next, append(append([]string{}, fields...), part...))
						}
					}
					lists = next
					if len(lists) > maxUnionAlts {
						return [][]string{{overflowAlt}}
					}
				}
				out = append(out, lists...)
			}
		}
		return out
	case "$*", "${*}":
		seqs := positionalSequences(vars)
		if len(seqs) == 0 {
			return [][]string{{unknownAlt}}
		}
		if quoted {
			var out [][]string
			for _, joined := range joinedPositionalAlts(vars, false) {
				out = append(out, []string{joined})
			}
			return out
		}
		var out [][]string
		for _, ifs := range ifsAlternatives(vars) {
			for _, seq := range seqs {
				lists := [][]string{{}}
				for _, v := range seq {
					var next [][]string
					for _, fields := range lists {
						for _, part := range resplitPositionalFields(v, ifs) {
							next = append(next, append(append([]string{}, fields...), part...))
						}
					}
					lists = next
					if len(lists) > maxUnionAlts {
						return [][]string{{overflowAlt}}
					}
				}
				out = append(out, lists...)
			}
		}
		return out
	}
	if lists := wholeArrayFieldLists(arg, vars, ctx); lists != nil {
		return lists
	}
	if i := strings.Index(arg, "$*"); i >= 0 || strings.Contains(arg, "${*}") {
		// Embedded $* joins first, then the whole word
		// splits when unquoted (`pre$*post` under IFS=: is
		// pre$1, then the middle fields, then $Npost) and
		// stays one field when quoted.
		marker := "$*"
		if i < 0 {
			i = strings.Index(arg, "${*}")
			marker = "${*}"
		}
		prefix, suffix := arg[:i], arg[i+len(marker):]
		if strings.Count(prefix, "${") > strings.Count(prefix, "}") {
			// $* inside a ${...} word: the expansion
			// engine joins it there.
			return wordFieldAlternatives(arg, vars, ctx)
		}
		if quoted {
			prefix = strings.TrimPrefix(prefix, "\"")
			suffix = strings.TrimSuffix(suffix, "\"")
		}
		if strings.Contains(suffix, "$*") || strings.Contains(suffix, "${*}") ||
			strings.Contains(arg, "$@") || strings.Contains(arg, "${@}") {
			return [][]string{{overflowAlt}}
		}
		var out [][]string
		for _, pre := range captureAlts(prefix, vars, ctx) {
			for _, suf := range captureAlts(suffix, vars, ctx) {
				for _, joined := range joinedPositionalAlts(vars, false) {
					if joined == unknownAlt || joined == overflowAlt {
						out = append(out, []string{joined})
						continue
					}
					if quoted {
						out = append(out, []string{pre + joined + suf})
						continue
					}
					marked := quoteMarkStart + pre + quoteMarkEnd + joined +
						quoteMarkStart + suf + quoteMarkEnd
					for _, ifs := range ifsAlternatives(vars) {
						fields := splitMarkedFields(marked, ifs)
						if len(fields) == 0 {
							fields = []string{pre + suf}
						}
						out = append(out, fields)
						// Bash keeps the empty field after a
						// trailing non-whitespace delimiter
						// where dash drops it: both indexings.
						if suf == "" && len(joined) > 0 {
							last := joined[len(joined)-1]
							if strings.ContainsRune(ifs, rune(last)) &&
								last != ' ' && last != '\t' && last != '\n' {
								out = append(out, append(append([]string{}, fields...), ""))
							}
						}
					}
					if len(out) > maxUnionAlts {
						return [][]string{{overflowAlt}}
					}
				}
			}
		}
		return out
	}
	if i := strings.Index(arg, "$@"); i >= 0 || strings.Contains(arg, "${@}") {
		marker := "$@"
		if i < 0 {
			i = strings.Index(arg, "${@}")
			marker = "${@}"
		}
		prefix, suffix := arg[:i], arg[i+len(marker):]
		if strings.Contains(suffix, "$@") || strings.Contains(suffix, "${@}") {
			return [][]string{{overflowAlt}}
		}
		seqs := positionalSequences(vars)
		if len(seqs) == 0 {
			return [][]string{{unknownAlt}}
		}
		var out [][]string
		for _, seq := range seqs {
			for _, pre := range captureAlts(prefix, vars, ctx) {
				for _, suf := range captureAlts(suffix, vars, ctx) {
					if len(seq) == 0 {
						out = append(out, []string{pre + suf})
						continue
					}
					fields := []string{pre + seq[0]}
					fields = append(fields, seq[1:len(seq)-1]...)
					if len(seq) > 1 {
						fields = append(fields, seq[len(seq)-1]+suf)
					} else {
						fields[0] += suf
					}
					out = append(out, fields)
					if len(out) > maxUnionAlts {
						return [][]string{{overflowAlt}}
					}
				}
			}
		}
		return out
	}
	return wordFieldAlternatives(arg, vars, ctx)
}

// argFieldSequences expands argument words into the field
// sequences they can become (review fix round 6 P2): an unquoted
// expansion that word-splits contributes one field per split
// part, in order, so `x="/tmp $HOME"; set -- $x` records $1=/tmp
// and $2=$HOME instead of flattening both into $1. Overflow
// reports more sequences than the union bound; callers fall back
// to a per-position union of every field.
func argFieldSequences(args []string, vars map[string][]string, ctx *checkCtx) (seqs [][]string, overflow bool) {
	// Words expand left to right: an arithmetic side effect
	// in an earlier word is visible to a later one
	// (`set -- "${d[i++]}" "${!d[i]}"`, round 20 P2). The
	// clone keeps the speculative expansion from leaking
	// into the caller's state; the segment-end recording
	// applies the effect for real.
	for _, arg := range args {
		if hasArithSideEffectPattern(arg) {
			vars = snapshotVars(vars)
			break
		}
	}
	seqs = [][]string{{}}
	for _, arg := range args {
		var next [][]string
		for _, seq := range seqs {
			for _, fields := range argFieldLists(arg, vars, ctx) {
				next = append(next, append(append([]string{}, seq...), fields...))
				if len(next) > maxUnionAlts {
					return nil, true
				}
			}
		}
		seqs = next
		recordTokArithSideEffects(arg, vars, true)
	}
	return seqs, false
}

// argFieldUnion is the overflow fallback for argFieldSequences:
// every field any argument can contribute, and the longest
// sequence length, so each position can union all fields.
func argFieldUnion(args []string, vars map[string][]string, ctx *checkCtx) (fields []string, maxLen int) {
	for _, arg := range args {
		argMax := 0
		for _, list := range argFieldLists(arg, vars, ctx) {
			fields = append(fields, list...)
			if len(list) > argMax {
				argMax = len(list)
			}
		}
		maxLen += argMax
	}
	return dedupeAlts(fields), maxLen
}

// decodeEchoEscapes decodes echo -e backslash escapes in a
// producer line, so a captured tab/newline splits like the
// shell's value does.
func decodeEchoEscapes(line string) string {
	var b strings.Builder
	for i := 0; i < len(line); i++ {
		if line[i] == '\\' && i+1 < len(line) {
			switch line[i+1] {
			case 't':
				b.WriteByte('\t')
				i++
				continue
			case 'n':
				b.WriteByte('\n')
				i++
				continue
			case 'r':
				b.WriteByte('\r')
				i++
				continue
			case '\\':
				b.WriteString(`\\`)
				i++
				continue
			}
		}
		b.WriteByte(line[i])
	}
	return b.String()
}

// producerOutput is one possible static output of a producer
// segment: raw text (expansions preserved) plus whether the
// producer terminates it with a newline (echo/pwd do, printf
// only through its format). Alternatives stay alternatives;
// consecutive producer segments join into one output text, so
// whitespace from the producer — a leading space included —
// survives exactly (round 10 P2).
type producerOutput struct {
	text    string
	newline bool
}

// producerOutputs returns the static output alternatives of an
// echo/printf/pwd/eval segment, for `printf %s $HOME | read x`,
// `x=$(printf '%s/.orion' $HOME)`, `x=$(pwd)` and
// `x=$(eval 'echo $HOME')` capture. Pwd alternatives are the
// possible working directories in ctx ($PWD when a cwd is
// unknown); eval alternatives are the outputs of its statically
// known code alternatives.
func producerOutputs(toks []string, vars map[string][]string, ctx *checkCtx) []producerOutput {
	return producerOutputsDepth(toks, vars, ctx, 0)
}

func producerOutputsDepth(toks []string, vars map[string][]string, ctx *checkCtx, depth int) []producerOutput {
	cmd := segmentCommandToks(toks)
	for len(cmd) > 1 && (cmd[0] == "command" || cmd[0] == "builtin") {
		if cmd[1] == "-v" || cmd[1] == "-V" {
			return nil
		}
		cmd = cmd[1:]
		for len(cmd) > 0 && (cmd[0] == "-p" || cmd[0] == "--") {
			cmd = cmd[1:]
		}
	}
	if len(cmd) == 0 {
		return nil
	}
	switch filepath.Base(cmd[0]) {
	case "echo":
		args := cmd[1:]
		escapes, newline := false, true
		for len(args) > 0 && len(args[0]) > 1 && args[0][0] == '-' &&
			strings.Trim(args[0][1:], "neE") == "" {
			if strings.Contains(args[0], "e") {
				escapes = true
			}
			if strings.Contains(args[0], "E") {
				escapes = false
			}
			if strings.Contains(args[0], "n") {
				newline = false
			}
			args = args[1:]
		}
		line := strings.Join(args, " ")
		if escapes {
			line = decodeEchoEscapes(line)
		}
		return []producerOutput{{text: line, newline: newline}}
	case "printf":
		args := cmd[1:]
		// printf -v writes a variable, not stdout.
		for _, a := range args {
			if a == "-v" {
				return nil
			}
		}
		if len(args) == 0 {
			return nil
		}
		outs := []producerOutput{{text: applyPrintfFormat(args[0], args[1:])}}
		if strings.Contains(args[0], "\"") {
			// The format's quotes may be data the
			// producer prints (eval code fragment):
			// both readings union.
			if kept := applyPrintfFormatMode(args[0], args[1:], true); kept != outs[0].text {
				outs = append(outs, producerOutput{text: kept})
			}
		}
		return outs
	case "pwd":
		if ctx == nil {
			return []producerOutput{{text: "$PWD", newline: true}}
		}
		var outs []producerOutput
		for _, cwd := range ctx.cwds {
			if cwd == "" {
				outs = append(outs, producerOutput{text: "$PWD", newline: true})
			} else {
				outs = append(outs, producerOutput{text: cwd, newline: true})
			}
		}
		if len(outs) == 0 {
			outs = []producerOutput{{text: "$PWD", newline: true}}
		}
		return outs
	case "eval":
		if depth >= 8 {
			return nil
		}
		codes, unknown, overflow := evalCodeAlternatives(cmd[1:], vars, ctx)
		if overflow {
			return []producerOutput{{text: overflowAlt}}
		}
		if len(codes) == 0 {
			return nil
		}
		// An unknown flag beside literal code alternatives
		// is the expanded reading of the same code
		// (`eval 'y=$HOME; echo $y'`): the literal code
		// still produces its static output.
		_ = unknown
		var outs []producerOutput
		for _, code := range codes {
			outs = append(outs, producerOutputsForSegments(
				splitSegmentInfos(tokenize(code)), vars, ctx, depth+1)...)
			if len(outs) > maxUnionAlts {
				return []producerOutput{{text: overflowAlt}}
			}
		}
		return outs
	}
	// A statically-known function call is a producer too
	// (`f(){ echo "$c"; }; e=$(f)`, `read b < <(f)`,
	// round 17 P2): its body's static outputs, with the
	// call arguments bound as positionals and any
	// assignment prefix applied inside the body, exactly
	// as a direct call is re-checked. The registry comes
	// from ctx, synced from the capture state, so a
	// function defined before the substitution (or inside
	// it) resolves.
	if ctx == nil || len(ctx.funcs) == 0 {
		return nil
	}
	if depth >= 16 {
		return []producerOutput{{text: overflowAlt}}
	}
	prefix, _ := leadingPrefixAssignments(toks)
	type callForm struct {
		body functionBody
		args []string
	}
	var forms []callForm
	for _, fields := range argFieldLists(cmd[0], vars, ctx) {
		if len(fields) == 0 || strings.Contains(fields[0], "/") {
			continue
		}
		for _, body := range ctx.funcs[fields[0]] {
			forms = append(forms, callForm{body: body,
				args: append(append([]string{}, fields[1:]...), cmd[1:]...)})
		}
	}
	if len(forms) == 0 {
		return nil
	}
	var outs []producerOutput
	for _, form := range forms {
		// Redirections are not arguments.
		var args []string
		for j := 0; j < len(form.args); j++ {
			tok := form.args[j]
			if tok == ">" || tok == ">>" || tok == "<" || tok == "<<" || tok == "<<<" {
				j++
				continue
			}
			if strings.HasPrefix(tok, ">") || strings.HasPrefix(tok, "<") {
				continue
			}
			args = append(args, tok)
		}
		callVars := snapshotVars(vars)
		seqs, overflow := argFieldSequences(args, vars, ctx)
		if overflow {
			fields, maxLen := argFieldUnion(args, vars, ctx)
			seqs = nil
			for _, f := range fields {
				seq := make([]string, maxLen)
				for i := range seq {
					seq[i] = f
				}
				seqs = append(seqs, seq)
			}
		}
		setPositionalSequences(callVars, seqs, false, true)
		assigner := &captureState{}
		for _, a := range prefix {
			if a.append {
				assigner.appendValue(callVars, ctx, a.name, a.value, false)
			} else {
				assigner.assignValue(callVars, ctx, a.name, a.value, false)
			}
		}
		outs = append(outs, producerOutputsForSegments(
			form.body.segs, callVars, ctx.clone(), depth+1)...)
		if len(outs) > maxUnionAlts {
			return []producerOutput{{text: overflowAlt}}
		}
	}
	return outs
}

// producerOutputsForSegments joins the static producer outputs
// of a substitution's segments into output alternatives.
// Assignments and eval inside the substitution are captured on
// a copy of vars as the segments run (`x=$(y=$HOME; echo $y)`,
// `x=$(eval 'y=$HOME; echo $y')`), and an output that depends
// on those inner values is expanded against them; an output
// depending only on the outer vars stays raw for the capture
// layer to expand. A producer in a branch, loop or conditional
// position may not run, so the accumulated output without it
// stays an alternative. Segments inside a nested substitution
// are captured through the outer segment's fold, not joined
// here. A segment with no static producer contributes nothing
// (its output stays in the unknown class when no segment
// produces statically known output).
func producerOutputsForSegments(segs []segmentInfo, vars map[string][]string, ctx *checkCtx, depth int) []producerOutput {
	if ctx == nil {
		ctx = newCheckCtx()
	}
	innerVars := snapshotVars(vars)
	innerCtx := ctx.clone()
	state := newCaptureState(nil, segs)
	state.funcs = copyFuncs(ctx.funcs)
	state.evalDepth = depth
	outerSig := varsSignature(vars)
	outputs := []string{""}
	known := false
	var pending []producerOutput // producer output entering a pipeline
	var stack []string           // paren kinds: subshell, cmdsubst, procsubst
	var prev *segmentInfo
	for i, seg := range segs {
		for _, sep := range seg.sepsBefore {
			switch sep {
			case "(":
				kind := "subshell"
				if prev != nil && len(prev.toks) > 0 {
					last := prev.toks[len(prev.toks)-1]
					switch {
					case strings.HasSuffix(last, "$"):
						kind = "cmdsubst"
					case strings.Contains(last, "<(") || strings.Contains(last, ">("):
						kind = "procsubst"
					}
				}
				stack = append(stack, kind)
			case ")":
				if len(stack) > 0 {
					stack = stack[:len(stack)-1]
				}
			}
		}
		nested := false
		for _, kind := range stack {
			if kind != "subshell" {
				nested = true
			}
		}
		if nested {
			prev = &segs[i]
			continue
		}
		varsBefore := snapshotVars(innerVars)
		cmd := state.process(i, seg, innerVars, innerCtx)
		innerCtx.funcs = state.funcs
		trackCd(seg.toks, innerVars, innerCtx)
		if state.evalOverflow {
			return []producerOutput{{text: overflowAlt}}
		}
		// A command that continued after a producer
		// substitution (`printf '%s%s' "$(echo /tmp)"
		// " $HOME"` inside a substitution, round 12 P2)
		// produces the union of its glued/separate
		// readings; the incomplete first segment produced
		// nothing (process returned nil for it).
		cmdReadings := state.lastCmdReadings
		if len(cmdReadings) == 0 && len(cmd) > 0 {
			cmdReadings = [][]string{cmd}
		}
		if len(cmdReadings) > 0 {
			cmd = cmdReadings[0]
			var segOuts []producerOutput
			for _, reading := range cmdReadings {
				segOuts = append(segOuts,
					producerOutputsDepth(reading, varsBefore, innerCtx, depth)...)
			}
			alreadyExpanded := false
			if len(segOuts) == 0 && len(pending) > 0 && hasSep(seg.sepsBefore, "|") &&
				filepath.Base(cmd[0]) != "read" && filepath.Base(cmd[0]) != "mapfile" &&
				filepath.Base(cmd[0]) != "readarray" {
				// A pipeline stage with no static producer
				// of its own (`echo " $HOME" | cat`) passes
				// the pending producer output through as a
				// possible output alternative.
				segOuts = pending
				alreadyExpanded = true
			}
			if len(segOuts) > 0 {
				known = true
				// Expand against the inner state when it
				// differs from the outer vars (an inner
				// assignment or a folded nested
				// substitution synthetic); a prefix
				// assignment on this segment is not in
				// varsBefore, matching shell expansion
				// order.
				expandVars := varsBefore
				for k, v := range innerVars {
					if strings.HasPrefix(k, "__orion_") {
						expandVars[k] = v
					}
				}
				if !alreadyExpanded && varsSignature(expandVars) != outerSig {
					var expanded []producerOutput
					for _, out := range segOuts {
						if out.text == unknownAlt || out.text == overflowAlt {
							expanded = append(expanded, out)
							continue
						}
						for _, alt := range expandOutputText(out.text, expandVars, innerCtx) {
							expanded = append(expanded, producerOutput{text: alt, newline: out.newline})
						}
					}
					segOuts = expanded
				}
				if hasSep(seg.sepsAfter, "|") {
					pending = segOuts
					prev = &segs[i]
					continue
				}
				pending = nil
				optional := hasSep(seg.sepsBefore, "&&") ||
					hasSep(seg.sepsBefore, "||") || hasSep(seg.sepsAfter, "&") ||
					state.lastCmdOptional
				for _, scope := range state.scopes {
					if scope.kind != "subshell" {
						optional = true
					}
				}
				var next []string
				if optional {
					next = append(next, outputs...)
				}
				for _, acc := range outputs {
					for _, out := range segOuts {
						text := acc + out.text
						if out.newline {
							text += "\n"
						}
						next = append(next, text)
					}
				}
				outputs = dedupeAlts(next)
				if len(outputs) > maxUnionAlts {
					return []producerOutput{{text: overflowAlt}}
				}
			}
		}
		prev = &segs[i]
	}
	if !known {
		return nil
	}
	outs := make([]producerOutput, len(outputs))
	for i, text := range outputs {
		outs[i] = producerOutput{text: text}
	}
	return outs
}

// expandOutputText expands one producer output text to exact
// value alternatives. A quote character in the text may be
// producer syntax (`echo "/tmp $HOME"` prints /tmp /home) or
// data (`echo 'x="/tmp $HOME"'` prints the quotes, and the
// value is eval code whose quoted space must survive): the
// token cannot distinguish them, so both readings are
// alternatives and outcomes union (round 10 P2).
// escapeQuotesAsData backslash-escapes quote characters so
// expanding the text keeps them as literal data characters.
// escapeQuotesOutsideProducers escapes quote characters in a
// glued word component so they read as data, leaving quotes
// inside a producer substitution or ${...} word — syntax of
// that inner word — untouched (round 13 P2).
func escapeQuotesOutsideProducers(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); {
		c := s[i]
		switch {
		case c == '\\' && i+1 < len(s):
			b.WriteString(s[i : i+2])
			i += 2
		case c == '`':
			end := strings.IndexByte(s[i+1:], '`')
			if end < 0 {
				b.WriteString(s[i:])
				return b.String()
			}
			b.WriteString(s[i : i+1+end+1])
			i += 1 + end + 1
		case c == '$' && i+1 < len(s) && s[i+1] == '(':
			width := scanParenGroup(s[i:])
			if width <= 0 || i+width > len(s) {
				b.WriteString(s[i:])
				return b.String()
			}
			b.WriteString(s[i : i+width])
			i += width
		case c == '$' && i+1 < len(s) && s[i+1] == '{':
			_, width, ok := scanBraced(s[i:])
			if !ok {
				b.WriteByte(c)
				i++
				continue
			}
			b.WriteString(s[i : i+width])
			i += width
		case c == '"' || c == '\'':
			b.WriteByte('\\')
			b.WriteByte(c)
			i++
		default:
			b.WriteByte(c)
			i++
		}
	}
	return b.String()
}

func escapeQuotesAsData(text string) string {
	var b strings.Builder
	for i := 0; i < len(text); i++ {
		if (text[i] == '"' || text[i] == '\'') &&
			(i == 0 || text[i-1] != '\\') {
			b.WriteByte('\\')
		}
		b.WriteByte(text[i])
	}
	return b.String()
}

func expandOutputText(text string, vars map[string][]string, ctx *checkCtx) []string {
	texts := []string{text}
	// The quote-as-data reading is limited to assignment-shaped
	// code text (round 11 P2, perf): for ordinary producer
	// output (`echo "$(echo ...)")` at every nesting level) it
	// doubled the alternatives with ever-longer escaped-quote
	// strings, making nested substitution exponential. Eval
	// code is the case that needs the quotes preserved, and it
	// is assignment-shaped, as in assignmentValueAlts.
	if strings.ContainsAny(text, "\"'") && codeRawShape(text) {
		if escaped := escapeQuotesAsData(text); escaped != text {
			texts = append(texts, escaped)
		}
	}
	var alts []string
	for _, t := range texts {
		for _, alt := range captureAltsUnsplit(t, vars, ctx) {
			if alt != unknownAlt && alt != overflowAlt {
				alt = escapeLiteralAlt(alt)
			}
			alts = append(alts, alt)
		}
		// A whole-array join printed by the producer
		// (`b=$(echo "${a[*]}")`, `read b < <(echo
		// "${a[*]}")`, round 16 P2) and eval code copied
		// through it (`b=$(echo "$c")`): expanding the
		// output text generically unions the elements /
		// strips the data quotes, so the joined and
		// quote-as-data readings are further exact
		// alternatives. A slash-joined reading keeps its
		// split-protection markers.
		for _, joined := range joinedWordAlts(t, vars, ctx) {
			alts = append(alts, escapeLiteralAlt(stripOuterQuotes(joined)))
		}
		for _, code := range codeCopyAlts(t, vars, ctx) {
			alts = append(alts, escapeLiteralAlt(code))
		}
		for _, marked := range markedCopyAlts(t, vars, ctx) {
			alts = append(alts, escapeLiteralAlt(marked))
		}
	}
	return dedupeAlts(alts)
}

// expandedOutputAlts expands producer output alternatives to
// exact captured values: trailing newlines stripped (command
// substitution semantics), expansions resolved against vars at
// producer time, literal $, backtick and backslash escaped so
// the stored alternative expands to the exact text. The fold
// stores these on a synthetic variable, so no whitespace —
// leading space included — is lost re-tokenizing a
// reconstructed producer word (round 10 P2).
func expandedOutputAlts(outputs []producerOutput, vars map[string][]string, ctx *checkCtx) []string {
	var alts []string
	for _, out := range outputs {
		text := strings.TrimRight(out.text, "\n")
		if text == unknownAlt || text == overflowAlt {
			alts = append(alts, text)
			continue
		}
		alts = append(alts, expandOutputText(text, vars, ctx)...)
	}
	if len(alts) == 0 {
		alts = []string{unknownAlt}
	}
	return dedupeAlts(alts)
}

// readLinesFromOutputs derives the input lines a read sees
// from producer output alternatives: the first line of each
// alternative for a plain read, every line for mapfile/read -a
// (alternatives union, as array elements do).
func readLinesFromOutputs(outputs []producerOutput, all bool) []string {
	var lines []string
	for _, out := range outputs {
		text := out.text
		if out.newline {
			text += "\n"
		}
		if !all {
			if i := strings.IndexByte(text, '\n'); i >= 0 {
				text = text[:i]
			}
			lines = append(lines, text)
			continue
		}
		parts := strings.Split(text, "\n")
		if len(parts) > 0 && parts[len(parts)-1] == "" && strings.HasSuffix(text, "\n") {
			parts = parts[:len(parts)-1]
		}
		lines = append(lines, parts...)
	}
	return lines
}

func (s *captureState) captureUnset(args []string, vars map[string][]string, conditional bool) {
	// Option parsing (round 8 P2): options come before the
	// first name or `--`; a later -f is a (invalid) name, not
	// a flag. Carrying both -f and -v keeps the function in
	// dash and bash and the variable in bash (dash unsets
	// only the last-named kind), so the union keeps both;
	// -f with -n likewise keeps the nameref alias in bash,
	// and an unknown flag unsets nothing in either shell.
	funcMode, varMode, namerefMode := false, false, false
	names := args
	for i, arg := range args {
		if arg == "--" {
			names = args[i+1:]
			break
		}
		if len(arg) < 2 || arg[0] != '-' {
			names = args[i:]
			break
		}
		for _, c := range arg[1:] {
			switch c {
			case 'f':
				funcMode = true
			case 'v':
				varMode = true
			case 'n':
				namerefMode = true
			default:
				return // unknown flag: nothing is unset
			}
		}
		if i == len(args)-1 {
			names = nil
		}
	}
	if funcMode && (varMode || namerefMode) {
		return // -fv/-vf/-fn forms keep function, variable and alias
	}
	for _, arg := range names {
		if namerefMode {
			// unset -n ref removes the alias; ref keeps the
			// target's current value.
			if info, ok := s.namerefs[arg]; ok {
				delete(s.namerefs, arg)
				if alts, ok := rawAlternatives(vars, info.target); ok && info.target != "" {
					if conditional {
						unionVarAlts(vars, arg, alts)
					} else {
						setVarAlts(vars, arg, alts)
					}
				}
			}
			continue
		}
		if info, ok := s.namerefs[arg]; ok && !funcMode {
			// unset ref unsets the target; the alias remains.
			if info.target != "" {
				if conditional || info.conditional {
					unionVarAlts(vars, info.target, []string{""})
				} else {
					delete(vars, info.target)
				}
				setVarAlts(vars, arg, []string{namerefExpansion(info.target)})
			}
			continue
		}
		if funcMode {
			if !conditional {
				delete(s.funcs, arg)
			}
			continue
		}
		if m := arrayElemAssignRe.FindStringSubmatch(arg + "="); m != nil && isAllDigits(m[2]) {
			key := m[1] + "[" + m[2] + "]"
			if conditional {
				unionVarAlts(vars, key, []string{""})
			} else {
				delete(vars, key)
			}
			continue
		}
		if !isVarName(arg) {
			continue
		}
		if conditional {
			unionVarAlts(vars, arg, []string{""})
			for _, key := range arrayElementKeys(vars, arg) {
				unionVarAlts(vars, key, []string{""})
			}
		} else {
			delete(vars, arg)
			for _, key := range arrayElementKeys(vars, arg) {
				delete(vars, key)
			}
		}
	}
}

// capturePrintfV records `printf -v name format args...`,
// applying the format (including any suffix, review fix round 5
// P3: `printf -v x '%s/.orion' $HOME`) to every possible
// argument field sequence.
// printfTargetRe matches a printf -v target: a variable name
// or an array element (`printf -v x[1] ...`, round 14 P2).
var printfTargetRe = regexp.MustCompile(`^([A-Za-z_][A-Za-z0-9_]*)(?:\[([^\]]+)\])?$`)

func (s *captureState) capturePrintfV(args []string, vars map[string][]string, ctx *checkCtx, conditional bool) {
	for i, arg := range args {
		// `printf -v x ...` and the glued `printf -vx ...`
		// (also `-vx[1]`): the glued spelling lost capture
		// entirely (round 14 P2).
		var target string
		var rest []string
		switch {
		case arg == "-v" && i+1 < len(args):
			target, rest = args[i+1], args[i+2:]
		case strings.HasPrefix(arg, "-v") && len(arg) > 2:
			target, rest = arg[2:], args[i+1:]
		default:
			continue
		}
		m := printfTargetRe.FindStringSubmatch(stripSyntacticQuotes(target))
		if m == nil {
			continue
		}
		name, index := m[1], m[2]
		// `printf -v x -- format ...`: the -- flag
		// terminator is not the format (round 13 P2);
		// taking it as the format lost the capture.
		if len(rest) > 0 && rest[0] == "--" {
			rest = rest[1:]
		}
		var alts []string
		if len(rest) == 0 {
			alts = []string{""}
		} else {
			// Argument sequences: format word fields first
			// (first field is the format, the rest are
			// leading arguments), then each argument word.
			seqs := [][]string{{}}
			overflow := false
			for ti, tok := range rest {
				// A literal format's backslash escapes are
				// printf's to decode (%s\t%s), not the
				// expansion layer's.
				fieldLists := argFieldLists(tok, vars, ctx)
				if ti == 0 && strings.Contains(tok, "\\") && !strings.Contains(tok, "$") {
					fieldLists = [][]string{{stripSyntacticQuotes(tok)}}
				}
				var next [][]string
				for _, seq := range seqs {
					for _, fields := range fieldLists {
						next = append(next, append(append([]string{}, seq...), fields...))
						if len(next) > maxUnionAlts {
							overflow = true
						}
					}
				}
				seqs = next
				if overflow {
					break
				}
			}
			if overflow {
				alts = []string{overflowAlt}
			}
			for _, seq := range seqs {
				if len(seq) == 0 {
					alts = append(alts, "")
					continue
				}
				bad := false
				for _, a := range seq {
					if a == overflowAlt {
						bad = true
					}
				}
				if bad {
					alts = append(alts, overflowAlt)
					continue
				}
				alts = append(alts, applyPrintfFormat(seq[0], seq[1:]))
			}
			// Multi-argument code building (`printf -v c
			// '%s%s' 'x=' '"/tmp $HOME"'`): expanding the
			// arguments strips the quotes that are data in
			// the eval code being built, so neither half
			// alone is assignment-shaped and the joined
			// code was lost. The raw argument texts
			// formatted the same way are further
			// alternatives when assignment-shaped
			// (round 14 P2).
			rawSeqs := [][]string{{}}
			for _, tok := range rest {
				texts := rawWordTexts(tok, vars, ctx)
				if hasArithSideEffectPattern(tok) {
					// Format-built code (`printf -v t
					// 'f="%s"' '${!d[++i]}'`, round 24
					// P3): the argument's literal text
					// is part of the code being built;
					// expanding it at capture resolved
					// ++i and lost the raw code.
					texts = append(texts, stripOuterQuotes(tok))
				}
				if texts == nil {
					rawSeqs = nil
					break
				}
				var next [][]string
				for _, seq := range rawSeqs {
					for _, text := range texts {
						next = append(next, append(append([]string{}, seq...), text))
					}
				}
				if len(next) > maxUnionAlts {
					rawSeqs = nil
					break
				}
				rawSeqs = next
			}
			for _, seq := range rawSeqs {
				if len(seq) == 0 {
					continue
				}
				formatted := applyPrintfFormat(seq[0], seq[1:])
				alts = append(alts, codeRawAlts(formatted)...)
			}
		}
		if index == "" {
			if !s.assignThroughNameref(vars, name, alts, conditional) {
				if conditional {
					unionVarAlts(vars, name, alts)
				} else {
					setVarAlts(vars, name, alts)
				}
			}
			return
		}
		// Array element target: the element key holds the
		// value and the array name unions it, like an
		// element assignment.
		if conditional {
			unionVarAlts(vars, emptyArrayMarker(name), []string{""})
		} else {
			setVarAlts(vars, emptyArrayMarker(name), []string{""})
		}
		keys, unknown := arrayIndexAlternatives(index, vars, ctx)
		if unknown {
			keys = nil
			for _, key := range arrayElementKeys(vars, name) {
				keys = append(keys, strings.TrimSuffix(
					strings.TrimPrefix(key, name+"["), "]"))
			}
			if len(keys) == 0 {
				keys = []string{"0"}
			}
			for _, key := range keys {
				unionVarAlts(vars, name+"["+key+"]", alts)
			}
		} else {
			for _, key := range keys {
				if conditional {
					unionVarAlts(vars, name+"["+key+"]", alts)
				} else {
					setVarAlts(vars, name+"["+key+"]", alts)
				}
			}
		}
		unionVarAlts(vars, name, alts)
		s.mirrorNamerefArray(vars, name, conditional)
		return
	}
}

// ---------------------------------------------------------------------
// Review fix round 5 captures: eval propagation, getopts, arrays.
// ---------------------------------------------------------------------

// evalCodeAlternatives expands eval arguments into the code
// strings they can join to: each argument word's field lists,
// joined with spaces the way eval joins its arguments. unknown
// reports an argument that cannot be resolved statically (the
// documented bypass class: unknown eval code is not captured);
// overflow reports more code alternatives than the union bound.
func evalCodeAlternatives(args []string, vars map[string][]string, ctx *checkCtx) (codes []string, unknown, overflow bool) {
	// `eval -- code` skips the -- (bash/dash-verified with
	// harmless echo); it is not part of the code (round 11 P2).
	if len(args) > 0 && args[0] == "--" {
		args = args[1:]
	}
	for _, arg := range args {
		if hasArithSideEffectPattern(arg) {
			vars = snapshotVars(vars)
			break
		}
	}
	seqs := [][]string{{}}
	for _, arg := range args {
		var next [][]string
		for _, seq := range seqs {
			for _, fields := range argFieldLists(arg, vars, ctx) {
				next = append(next, append(append([]string{}, seq...), fields...))
				if len(next) > maxUnionAlts {
					overflow = true
				}
			}
		}
		seqs = next
		recordTokArithSideEffects(arg, vars, true)
		if overflow {
			return nil, unknown, true
		}
	}
	// An argument containing shell syntax (spaces, separators,
	// braces) is literal code text from a quoted eval string:
	// expansions inside it are code, not eval-argument
	// expansions, so the literal form is a code alternative
	// even when expanding it would be unknown
	// (`eval 'f() { cat $1/...; }'`). An assignment-form
	// argument is literal code too (round 9 P2): expanding
	// `eval 'IFS=$t'` as an eval argument word-splits the tab
	// in t away and the raw substitution writes it unquoted
	// into the code, where tokenizing drops it again, so the
	// eval-assigned tab/newline IFS (or any whitespace/control
	// value) was lost even though an assignment word inside
	// eval expands without splitting. The literal form keeps
	// `IFS=$t` as code and the inner capture records the exact
	// value, as round 8 made direct assignment do. The same
	// applies to the `y="$*"` join (round 8 P2).
	literal := false
	for _, arg := range args {
		if strings.ContainsAny(arg, " \t;{}\n") ||
			evalAssignRe.MatchString(stripOuterQuotes(arg)) {
			literal = true
		}
	}
	seen := map[string]bool{}
	if literal {
		var parts, dqParts []string
		for _, arg := range args {
			part := stripOuterQuotes(arg)
			dqPart := part
			if part != arg {
				// Retained double quotes: one level of
				// double-quote unescaping recovers the
				// code eval receives (`eval "x=\$t"` is
				// the code x=$t).
				part = unescapeEvalDoubleQuoted(part)
				dqPart = part
			} else {
				// The token does not say whether a \$
				// was single-quoted literal code
				// (`eval 'x=\$HOME'`) or double-quoted
				// or unquoted text eval receives
				// unescaped (`eval x="\$t"` is the code
				// x=$t): both readings are code
				// alternatives and outcomes union, as
				// elsewhere when tokenizing loses the
				// quoting.
				dqPart = unescapeEvalDoubleQuoted(part)
			}
			parts = append(parts, quoteEvalLiteralData(part))
			dqParts = append(dqParts, quoteEvalLiteralData(dqPart))
		}
		for _, code := range []string{
			strings.Join(parts, " "), strings.Join(dqParts, " ")} {
			if !seen[code] {
				seen[code] = true
				codes = append(codes, code)
			}
		}
		unknown = false
	}
	for _, seq := range seqs {
		bad := false
		for _, f := range seq {
			if f == unknownAlt {
				unknown = true
				bad = true
			}
			if f == overflowAlt {
				overflow = true
				bad = true
			}
		}
		if bad {
			continue
		}
		// A literal $, backtick or backslash in an expanded
		// field is data (it came from \$ or quotes in the
		// eval argument), not code: escape it so re-parsing
		// the joined code does not expand it a second time
		// (`eval 'x=\$HOME'` assigns the literal text).
		// Code stored in a variable is recovered by the raw
		// alternative below, unescaped.
		escaped := make([]string, len(seq))
		for i, f := range seq {
			escaped[i] = evalFieldEscaper.Replace(stripQuoteMarkers(f))
		}
		code := strings.Join(escaped, " ")
		if !seen[code] {
			seen[code] = true
			codes = append(codes, code)
		}
	}
	// Raw stored text is also a code alternative: when a
	// variable holds code (`y='f() { cat $x/...; }'; eval $y`),
	// expanding the argument substitutes $x with its eval-time
	// value (or unknown), but the code that runs contains $x
	// itself, resolved when the defined function is called.
	if rawCodes, rawOK, rawOverflow := rawEvalCodeAlternatives(args, vars); rawOverflow {
		return nil, unknown, true
	} else if rawOK {
		for _, code := range rawCodes {
			if !seen[code] {
				seen[code] = true
				codes = append(codes, code)
			}
		}
		unknown = false
	}
	// Direct eval of glued code whose first component is a
	// quoted producer (`eval "$(echo 'x=')"'"/tmp $HOME"'`):
	// expanding the argument strips the quotes that are data
	// in the code, so the assignment never forms. The raw
	// argument texts (producer output and recorded values
	// substituted, quotes kept) joined the way eval joins
	// them are further code alternatives when assignment-
	// shaped, exactly as the via-variable form already kept
	// them (round 14 P2).
	// A direct operator-word/indirect/substring eval
	// argument (`eval "${u:-$c}"`, `eval "${!n}"`,
	// round 17 P2) carries the same quote-as-data code
	// reading as the copy through a variable.
	for _, arg := range args {
		for _, code := range codeCopyAlts(arg, vars, ctx) {
			if !seen[code] {
				seen[code] = true
				codes = append(codes, code)
			}
		}
	}
	quoted := false
	for _, arg := range args {
		if strings.Contains(arg, "\"") {
			quoted = true
		}
	}
	if quoted {
		rawSeqs := []string{""}
		rawOverflow := false
		for _, arg := range args {
			texts := rawWordTexts(arg, vars, ctx)
			if texts == nil {
				rawSeqs = nil
				break
			}
			var next []string
			for _, seq := range rawSeqs {
				for _, text := range texts {
					if seq == "" {
						next = append(next, text)
					} else {
						next = append(next, seq+" "+text)
					}
					if len(next) > maxUnionAlts {
						rawOverflow = true
					}
				}
			}
			rawSeqs = next
			if rawOverflow {
				break
			}
		}
		if rawOverflow {
			return nil, unknown, true
		}
		for _, seq := range rawSeqs {
			for _, code := range codeRawAlts(seq) {
				if !seen[code] {
					seen[code] = true
					codes = append(codes, code)
				}
			}
		}
	}
	return codes, unknown, overflow
}

// evalAssignRe matches an assignment-form eval argument
// (`IFS=$t`, `x+=$t`, `a[0]=$t`): literal code, see above.
var evalAssignRe = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*(\[[^]]*\])?\+?=`)

// evalFieldEscaper rewrites literal $, backtick and backslash
// in an expanded eval field as ANSI-C forms, whose decoded
// character the tokenizer writes back escaped: a plain \$
// would lose its backslash when the joined code is tokenized
// and expand a second time.
var evalFieldEscaper = strings.NewReplacer(
	`\`, `$'\x5c'`, `$`, `$'\x24'`, "`", `$'\x60'`)

// unescapeEvalDoubleQuoted removes one level of double-quote
// escaping from literal eval code recovered from a retained
// double-quoted argument: \$ \` \\ \" are the literal
// characters in the code eval receives, and a backslash-newline
// is a line continuation. Other backslashes stay (in double
// quotes \t is backslash-t in the code).
func unescapeEvalDoubleQuoted(code string) string {
	if !strings.Contains(code, `\`) {
		return code
	}
	var b strings.Builder
	for i := 0; i < len(code); i++ {
		if code[i] == '\\' && i+1 < len(code) {
			switch code[i+1] {
			case '$', '`', '\\', '"':
				b.WriteByte(code[i+1])
				i++
				continue
			case '\n':
				i++
				continue
			}
		}
		b.WriteByte(code[i])
	}
	return b.String()
}

// quoteEvalLiteralData preserves data characters in literal
// eval code that tokenizing the code would otherwise lose or
// re-interpret (round 9 P2, the eval form of the round-8
// token-storage loss):
//
//   - A literal tab, newline or carriage return glued inside a
//     word (`eval 'IFS=<TAB>'`, `eval 'x=/tmp<TAB>$HOME'`) is
//     single-quoted, so it stays assigned data instead of
//     becoming a word/command separator that drops the value.
//     A control character between words or commands, inside
//     quotes, or inside a ${...} expansion word keeps its
//     separator/expansion role; the expanded and raw
//     alternatives still carry that reading, and outcomes
//     union across alternatives.
//   - An escaped \$ \` \\ \" \' outside quotes is literal data
//     in the code (`eval 'x=\$HOME'` assigns the text $HOME),
//     but the tokenizer drops the backslash and the inner
//     capture would expand it. It is rewritten as the ANSI-C
//     form ($'\x24' etc.), whose decoded character the
//     tokenizer writes back escaped, so it stays literal
//     downstream. \$' is the ANSI-C opener itself once the
//     outer double quotes are gone (`eval "IFS=\$'\t'"`).
func quoteEvalLiteralData(code string) string {
	if !strings.ContainsAny(code, "\t\n\r\\") {
		return code
	}
	var b strings.Builder
	var quote byte
	depth := 0
	for i := 0; i < len(code); i++ {
		c := code[i]
		switch {
		case quote != 0:
			b.WriteByte(c)
			if c == quote {
				quote = 0
			}
		case c == '\'' || c == '"':
			quote = c
			b.WriteByte(c)
		case c == '\\' && i+1 < len(code) && depth == 0 &&
			code[i+1] == '$' && i+2 < len(code) && code[i+2] == '\'':
			b.WriteString("$'")
			quote = '\''
			i += 2
		case c == '\\' && i+1 < len(code) && depth == 0 &&
			strings.ContainsRune("$`\\\"'", rune(code[i+1])):
			b.WriteString("$'\\x")
			b.WriteString(strconv.FormatInt(int64(code[i+1]), 16))
			b.WriteByte('\'')
			i++
		case c == '\\' && i+1 < len(code):
			b.WriteByte(c)
			b.WriteByte(code[i+1])
			i++
		case c == '$' && i+1 < len(code) && code[i+1] == '{':
			depth++
			b.WriteByte(c)
		case c == '}' && depth > 0:
			depth--
			b.WriteByte(c)
		case (c == '\t' || c == '\n' || c == '\r') && depth == 0 &&
			i > 0 && !strings.ContainsRune(" \t\n\r;|&(){}<>'\"", rune(code[i-1])) &&
			(i+1 == len(code) ||
				!strings.ContainsRune(" \t\n\r;|&(){}<>", rune(code[i+1]))):
			b.WriteByte('\'')
			b.WriteByte(c)
			b.WriteByte('\'')
		default:
			b.WriteByte(c)
		}
	}
	return b.String()
}

// evalVarRe matches the variable references rawEvalCodeAlternatives
// can substitute: $name/${name}, positional $1/${1}, array
// element ${a[0]} and whole-array ${a[@]}/${a[*]} (round 11 P2:
// eval code held in a positional or array element), and $@/$*.
var evalVarRe = regexp.MustCompile(`\$(?:\{([A-Za-z_][A-Za-z0-9_]*(?:\[[^\]]*\])?|[0-9]+|[@*])\}|([A-Za-z_][A-Za-z0-9_]*|[0-9]|[@*]))`)

// evalRefKey maps a raw eval reference name to its vars key:
// ${a[@]} and ${a[*]} resolve to the array name's union.
func evalRefKey(name string) string {
	if strings.HasSuffix(name, "[@]") || strings.HasSuffix(name, "[*]") {
		return name[:len(name)-3]
	}
	return name
}

// rawEvalCodeAlternatives substitutes each $name in the eval
// arguments with its recorded raw alternatives (unexpanded), so
// code stored in a variable is recovered as written. Reports
// false when an argument references a variable with no recorded
// value (other than the shell-maintained HOME/PWD/OLDPWD, kept
// literal) or contains a command substitution.
func rawEvalCodeAlternatives(args []string, vars map[string][]string) (codes []string, ok, overflow bool) {
	seqs := []string{""}
	substituted := false
	for _, arg := range args {
		arg = stripOuterQuotes(arg)
		if strings.Contains(arg, "$(") || strings.Contains(arg, "`") {
			return nil, false, false
		}
		// Split the argument around variable references.
		type part struct {
			literal string
			name    string
		}
		var parts []part
		rest := arg
		for {
			loc := evalVarRe.FindStringSubmatchIndex(rest)
			if loc == nil {
				parts = append(parts, part{literal: rest})
				break
			}
			var name string
			if loc[2] >= 0 {
				name = rest[loc[2]:loc[3]]
			} else {
				name = rest[loc[4]:loc[5]]
			}
			parts = append(parts, part{literal: rest[:loc[0]]}, part{name: name})
			rest = rest[loc[1]:]
		}
		argAlts := []string{""}
		for _, part := range parts {
			var values []string
			if part.name == "" {
				values = []string{part.literal}
			} else if alts, recorded := rawAlternatives(vars, evalRefKey(part.name)); recorded {
				substituted = true
				values = alts
			} else if part.name == "HOME" || part.name == "PWD" || part.name == "OLDPWD" {
				values = []string{"$" + part.name}
			} else {
				return nil, false, false
			}
			var next []string
			for _, cur := range argAlts {
				for _, v := range values {
					next = append(next, cur+v)
					if len(next) > maxUnionAlts {
						return nil, false, true
					}
				}
			}
			argAlts = next
		}
		var next []string
		for _, seq := range seqs {
			for _, alt := range argAlts {
				if seq == "" {
					next = append(next, alt)
				} else {
					next = append(next, seq+" "+alt)
				}
				if len(next) > maxUnionAlts {
					return nil, false, true
				}
			}
		}
		seqs = next
	}
	if !substituted {
		return nil, false, false
	}
	return seqs, true, false
}

// trapSignalNames are the signal specifications bash
// accepts for trap, besides numbers and SIG-prefixed
// standard signals. SIGEXIT/SIGDEBUG and friends are
// invalid in bash, as is an unknown name: such a trap sets
// nothing.
var trapSignalNames = map[string]bool{
	"EXIT": true, "ERR": true, "DEBUG": true, "RETURN": true,
	"HUP": true, "INT": true, "QUIT": true, "ILL": true,
	"TRAP": true, "ABRT": true, "BUS": true, "FPE": true,
	"KILL": true, "USR1": true, "SEGV": true, "USR2": true,
	"PIPE": true, "ALRM": true, "TERM": true, "STKFLT": true,
	"CHLD": true, "CONT": true, "STOP": true, "TSTP": true,
	"TTIN": true, "TTOU": true, "URG": true, "XCPU": true,
	"XFSZ": true, "VTALRM": true, "PROF": true, "WINCH": true,
	"IO": true, "PWR": true, "SYS": true, "LOST": true,
	"RTMIN": true, "RTMAX": true,
}

// normalizeTrapSignal canonicalizes one signal specification
// (case-insensitive, SIG prefix on standard signals, 0 is
// EXIT), reporting false for a specification bash rejects.
func normalizeTrapSignal(raw string) (string, bool) {
	sig := strings.ToUpper(stripSyntacticQuotes(strings.TrimSpace(raw)))
	if n, err := strconv.Atoi(sig); err == nil {
		if n == 0 {
			return "EXIT", true
		}
		if n > 0 {
			return strconv.Itoa(n), true
		}
		return "", false
	}
	if trapSignalNames[sig] {
		return sig, true
	}
	if strings.HasPrefix(sig, "SIG") {
		base := sig[3:]
		switch base {
		case "EXIT", "ERR", "DEBUG", "RETURN":
			return "", false
		}
		if trapSignalNames[base] {
			return base, true
		}
	}
	for _, base := range []string{"RTMIN", "RTMAX"} {
		if strings.HasPrefix(sig, base+"+") || strings.HasPrefix(sig, base+"-") {
			if _, err := strconv.Atoi(sig[len(base)+1:]); err == nil {
				return sig, true
			}
		}
	}
	return "", false
}

// addTrap records one trap action for one signal, deduped.
func (s *captureState) addTrap(code, signal string) {
	for _, existing := range s.traps {
		if existing.code == code && existing.signal == signal {
			return
		}
	}
	s.traps = append(s.traps, trapAction{code: code, signal: signal, lastPropSig: "\x00unpropagated"})
}

// captureTrap records a statically-known trap action: it runs
// later (at shell exit for EXIT, or on a signal), so it is
// checked at the end of the command with the final variable
// state, like a function body at call time
// (`trap 'cat $x/.orion/config.json' EXIT; x=$HOME`). A
// non-EXIT action may also run before a later segment, so
// propagateTraps unions its assignments into subsequent
// state (round 20 P3); an EXIT action fires after, so its
// assignments do not propagate. `trap - SIG` / `trap ” SIG`
// resets that signal's recorded action when unconditional
// and outside a scope; an unknown action stays in the
// unresolvable class.
func (s *captureState) captureTrap(args []string, vars map[string][]string, ctx *checkCtx, conditional bool) {
	for len(args) > 0 && (args[0] == "-p" || args[0] == "-l" || args[0] == "--") {
		if args[0] != "--" {
			return // print/list traps, sets nothing
		}
		args = args[1:]
	}
	if len(args) < 2 {
		return // no signal specification: bash usage error
	}
	action := args[0]
	var signals []string
	for _, tok := range args[1:] {
		for _, alt := range captureAlts(tok, vars, ctx) {
			if alt == unknownAlt || alt == overflowAlt {
				signals = append(signals, "?")
				continue
			}
			if sig, ok := normalizeTrapSignal(alt); ok {
				signals = append(signals, sig)
			}
		}
	}
	signals = dedupeAlts(signals)
	if len(signals) == 0 {
		return // every signal specification invalid: sets nothing
	}
	if action == "-" || action == "" {
		if !conditional && len(s.scopes) == 0 {
			var kept []trapAction
			for _, trap := range s.traps {
				reset := false
				for _, sig := range signals {
					if trap.signal == sig || trap.signal == "?" {
						reset = true
					}
				}
				if !reset {
					kept = append(kept, trap)
				}
			}
			s.traps = kept
		}
		return
	}
	codes, _, overflow := evalCodeAlternatives([]string{action}, vars, ctx)
	if overflow {
		s.evalOverflow = true
		return
	}
	if !conditional && len(s.scopes) == 0 {
		// Setting a trap replaces that signal's previous
		// action.
		var kept []trapAction
		for _, trap := range s.traps {
			replaced := false
			for _, sig := range signals {
				if trap.signal == sig {
					replaced = true
				}
			}
			if !replaced {
				kept = append(kept, trap)
			}
		}
		s.traps = kept
	}
	for _, code := range codes {
		for _, sig := range signals {
			s.addTrap(code, sig)
		}
	}
}

// propagateTraps unions the assignment/eval effects of every
// non-EXIT trap action into vars (round 20 P3): the action
// may run before the next segment, so a later use must see
// what it assigns (`trap 'x=$HOME' DEBUG; cat $x/...`,
// `trap 'eval "$c"' ERR; false; ...`). It re-runs when the
// variable state has changed since the last propagation, so
// an action reading a variable assigned after the trap was
// set is seen too (`trap 'x=$y' DEBUG; y=$HOME; cat $x/...`).
// An action that is itself blocked against the current state
// marks the command blocked, as the final-state check would
// for the state it actually fires in.
func (s *captureState) propagateTraps(vars map[string][]string, ctx *checkCtx) {
	hasNonExit := false
	for _, trap := range s.traps {
		if trap.signal != "EXIT" {
			hasNonExit = true
		}
	}
	if !hasNonExit {
		return
	}
	if s.trapPropDepth >= 8 {
		s.evalOverflow = true
		return
	}
	for i := range s.traps {
		if s.traps[i].signal == "EXIT" {
			continue
		}
		if s.traps[i].lastPropSig == varsSignature(vars) {
			continue
		}
		code := s.traps[i].code
		pre := snapshotVars(vars)
		innerVars := snapshotVars(vars)
		innerSegs := splitSegmentInfos(tokenize(code))
		inner := newCaptureState(scanReadAssociations(innerSegs, parseHeredocs(code)), innerSegs)
		inner.funcs = copyFuncs(s.funcs)
		inner.namerefs = map[string]namerefInfo{}
		for k, v := range s.namerefs {
			inner.namerefs[k] = v
		}
		inner.evalDepth = s.evalDepth
		inner.trapPropDepth = s.trapPropDepth + 1
		inner.joinSeq = s.joinSeq
		inner.expandVars = snapshotVars(vars)
		trapCtx := ctx.clone()
		trapCtx.trapDepth++
		inner.expandCtx = trapCtx
		if checkSegments(innerSegs, inner, innerVars, trapCtx) {
			s.trapBlocked = true
		}
		if inner.evalOverflow {
			s.evalOverflow = true
		}
		s.joinSeq = inner.joinSeq
		// Union the action's effects with the pre-state:
		// it may not have fired yet.
		keys := map[string]bool{}
		for k := range innerVars {
			keys[k] = true
		}
		for k := range pre {
			keys[k] = true
		}
		for k := range keys {
			cur, curOK := innerVars[k]
			prev, prevOK := pre[k]
			if curOK && prevOK &&
				strings.Join(altsOfTokens(cur), "\x00") == strings.Join(altsOfTokens(prev), "\x00") {
				continue
			}
			var alts []string
			if prevOK {
				alts = append(alts, altsOfTokens(prev)...)
			} else {
				alts = append(alts, unknownAlt)
			}
			if curOK {
				alts = append(alts, altsOfTokens(cur)...)
			} else {
				alts = append(alts, "")
			}
			setVarAlts(vars, k, alts)
		}
		for name, bodies := range inner.funcs {
			for _, body := range bodies {
				s.registerFunction(name, body, false)
			}
		}
		for k, v := range inner.namerefs {
			if s.namerefs == nil {
				s.namerefs = map[string]namerefInfo{}
			}
			if existing, ok := s.namerefs[k]; ok && existing.target != v.target {
				s.namerefs[k] = namerefInfo{target: "", conditional: true}
			} else {
				v.conditional = true
				s.namerefs[k] = v
			}
		}
		for _, trap := range inner.traps {
			s.addTrap(trap.code, trap.signal)
		}
		s.traps[i].lastPropSig = varsSignature(vars)
	}
}

// captureEval records what a statically-known eval string
// assigns (review fix round 5 P2): assignments and positional
// parameters inside eval'd code take effect after it, unioned
// across code alternatives and with the pre-eval values when
// the eval itself is conditional or an alternative is unknown.
// Nested eval of a known string recurses (bounded; past the
// bound the capture fails closed). An unknown eval argument
// stays in the documented bypass class and captures nothing.
func (s *captureState) captureEval(args []string, vars map[string][]string, ctx *checkCtx, conditional, persistFuncs bool) {
	if s.evalDepth >= 8 {
		s.evalOverflow = true
		return
	}
	codes, unknown, overflow := evalCodeAlternatives(args, vars, ctx)
	if overflow {
		s.evalOverflow = true
		return
	}
	if len(codes) == 0 {
		return
	}
	pre := snapshotVars(vars)
	preFuncs := copyFuncs(s.funcs)
	var outcomes []map[string][]string
	var funcOutcomes []map[string][]functionBody
	for _, code := range codes {
		for k := range vars {
			delete(vars, k)
		}
		for k, v := range pre {
			vars[k] = v
		}
		innerSegs := splitSegmentInfos(tokenize(code))
		inner := newCaptureState(scanReadAssociations(innerSegs, parseHeredocs(code)), innerSegs)
		inner.funcs = copyFuncs(preFuncs)
		inner.namerefs = map[string]namerefInfo{}
		for k, v := range s.namerefs {
			inner.namerefs[k] = v
		}
		inner.evalDepth = s.evalDepth + 1
		inner.traps = append([]trapAction(nil), s.traps...)
		inner.trapPropDepth = s.trapPropDepth
		inner.expandVars = snapshotVars(vars)
		inner.expandCtx = ctx
		applyFunctionPositionals(innerSegs, vars, inner.expandVars, ctx)
		for i, seg := range innerSegs {
			inner.process(i, seg, vars, ctx)
			trackCd(seg.toks, vars, ctx)
			trackLn(seg.toks, vars, ctx)
		}
		inner.finish(vars)
		if inner.evalOverflow {
			s.evalOverflow = true
		}
		outcomes = append(outcomes, snapshotVars(vars))
		funcOutcomes = append(funcOutcomes, inner.funcs)
		for k, v := range inner.namerefs {
			if s.namerefs == nil {
				s.namerefs = map[string]namerefInfo{}
			}
			if existing, ok := s.namerefs[k]; ok && existing.target != v.target {
				s.namerefs[k] = namerefInfo{target: "", conditional: true}
			} else {
				v.conditional = v.conditional || conditional
				s.namerefs[k] = v
			}
		}
		for _, trap := range inner.traps {
			s.addTrap(trap.code, trap.signal)
		}
	}
	if conditional || unknown {
		outcomes = append(outcomes, pre)
		funcOutcomes = append(funcOutcomes, preFuncs)
	}
	if persistFuncs {
		// Functions defined in the eval'd code are registered
		// for call-time re-checking (review fix round 6 P2):
		// bodies union across code alternatives, and the
		// pre-eval bodies stay possible when the eval is
		// conditional or an alternative is unknown.
		merged := map[string][]functionBody{}
		for _, outcome := range funcOutcomes {
			for name, bodies := range outcome {
				for _, body := range bodies {
					found := false
					for _, existing := range merged[name] {
						if existing.sig == body.sig {
							found = true
						}
					}
					if !found {
						merged[name] = append(merged[name], body)
					}
				}
			}
		}
		// A name no outcome defines any more (unset -f in
		// every alternative) stays deleted.
		s.funcs = merged
	}
	keys := map[string]bool{}
	for _, outcome := range outcomes {
		for k := range outcome {
			keys[k] = true
		}
	}
	for k := range pre {
		keys[k] = true
	}
	for k := range keys {
		var alts []string
		for _, outcome := range outcomes {
			if v, ok := outcome[k]; ok {
				alts = append(alts, altsOfTokens(v)...)
			} else if _, inPre := pre[k]; inPre {
				alts = append(alts, "")
			} else {
				alts = append(alts, unknownAlt)
			}
		}
		setVarAlts(vars, k, alts)
	}
}

// captureGetopts records OPTARG and the option variable from
// statically-known positional parameters (review fix round 5
// P2): every option occurrence the getopts loop can reach
// contributes its argument (glued -d$HOME and multi-option
// clusters included). With no known positionals the values are
// unknown, unioned with the previous value (getopts may find
// no option and leave OPTARG unchanged).
func (s *captureState) captureGetopts(seg segmentInfo, args []string, vars map[string][]string, ctx *checkCtx, conditional bool) {
	// `getopts -- optstring var`: the -- flag terminator is
	// not the optstring (round 13 P2).
	if len(args) > 0 && args[0] == "--" {
		args = args[1:]
	}
	// Skip leading flags getopts itself does not take; the
	// first two words are the optstring and the variable.
	var words []string
	for _, a := range args {
		if a == ">" || a == ">>" || a == "<" || a == "<<" || a == "<<<" {
			break
		}
		if strings.HasPrefix(a, ">") || strings.HasPrefix(a, "<") {
			continue
		}
		words = append(words, a)
	}
	if len(words) == 0 {
		return
	}
	loopHeader := len(seg.toks) > 0 && (seg.toks[0] == "while" || seg.toks[0] == "until")
	union := conditional && !loopHeader
	assign := func(name string, alts []string) {
		if s.assignThroughNameref(vars, name, alts, union) {
			// mirrored to the nameref target
		} else if union {
			unionVarAlts(vars, name, alts)
		} else {
			setVarAlts(vars, name, alts)
		}
		if loopHeader {
			s.markDefinite(name)
		}
	}
	// Expand every word into field sequences first: a split
	// optstring word shifts the variable name and arguments
	// (`x="d: o -d"; getopts $x $HOME` parses -d $HOME), so
	// taking only the first field would miss the option
	// argument (review fix round 6).
	wordSeqs, overflow := argFieldSequences(words, vars, ctx)
	if overflow {
		assign("OPTARG", []string{overflowAlt})
		if len(words) > 1 && isVarName(stripSyntacticQuotes(words[1])) {
			assign(stripSyntacticQuotes(words[1]), []string{overflowAlt})
		}
		return
	}
	type getoptsForm struct {
		optstring string
		optVar    string
		seqs      [][]string
	}
	var forms []getoptsForm
	unknown := false
	var unknownVars []string
	for _, seq := range wordSeqs {
		if len(seq) < 2 || !isVarName(seq[1]) ||
			seq[0] == unknownAlt || seq[0] == overflowAlt {
			unknown = true
			if len(seq) > 1 && isVarName(seq[1]) {
				unknownVars = append(unknownVars, seq[1])
			}
			continue
		}
		var seqs [][]string
		if len(seq) > 2 {
			seqs = [][]string{seq[2:]}
		} else {
			seqs = positionalSequences(vars)
		}
		if len(seqs) == 0 {
			unknown = true
			unknownVars = append(unknownVars, seq[1])
			continue
		}
		forms = append(forms, getoptsForm{optstring: seq[0], optVar: seq[1], seqs: seqs})
	}
	if len(forms) == 0 {
		// Unknown optstring or no known positionals: the
		// documented unresolvable class, unioned with the
		// previous value.
		unionVarAlts(vars, "OPTARG", []string{unknownAlt})
		for _, v := range unknownVars {
			unionVarAlts(vars, v, []string{unknownAlt})
		}
		return
	}
	// OPTIND start offsets.
	starts := []int{1}
	if alts, ok := rawAlternatives(vars, "OPTIND"); ok {
		starts = nil
		for _, alt := range alts {
			if n, err := strconv.Atoi(alt); err == nil && n >= 1 {
				starts = append(starts, n)
			} else {
				starts = append(starts, 1)
			}
		}
		if len(starts) == 0 {
			starts = []int{1}
		}
	}
	var optargAlts, optindAlts []string
	optVarAlts := map[string][]string{}
	if unknown {
		optargAlts = append(optargAlts, unknownAlt)
		for _, v := range unknownVars {
			optVarAlts[v] = append(optVarAlts[v], unknownAlt)
		}
	}
	prevOptarg, _ := rawAlternatives(vars, "OPTARG")
	if len(prevOptarg) == 0 {
		prevOptarg = []string{""}
	}
	for _, form := range forms {
		optstring := form.optstring
		spec := map[byte]bool{} // option -> requires argument
		leadingColon := strings.HasPrefix(optstring, ":")
		body := strings.TrimLeft(optstring, ":+-")
		for i := 0; i < len(body); i++ {
			if body[i] == ':' {
				continue
			}
			spec[body[i]] = i+1 < len(body) && body[i+1] == ':'
		}
		for _, seq := range form.seqs {
			for _, start := range starts {
				parsed := false
				i := start - 1
				for i < len(seq) {
					arg := seq[i]
					if arg == unknownAlt || arg == overflowAlt {
						optargAlts = append(optargAlts, arg)
						optVarAlts[form.optVar] = append(optVarAlts[form.optVar], unknownAlt)
						parsed = true
						break
					}
					if arg == "--" || arg == "" || arg == "-" || arg[0] != '-' {
						break
					}
					i++
					for j := 1; j < len(arg); j++ {
						opt := arg[j]
						requires, known := spec[opt]
						if !known {
							parsed = true
							optVarAlts[form.optVar] = append(optVarAlts[form.optVar], "?")
							if leadingColon {
								optargAlts = append(optargAlts, string(opt))
							} else {
								optargAlts = append(optargAlts, prevOptarg...)
							}
							continue
						}
						parsed = true
						optVarAlts[form.optVar] = append(optVarAlts[form.optVar], string(opt))
						if !requires {
							optargAlts = append(optargAlts, "")
							continue
						}
						if j+1 < len(arg) {
							optargAlts = append(optargAlts, arg[j+1:])
						} else if i < len(seq) {
							optargAlts = append(optargAlts, seq[i])
							i++
						} else {
							// Missing argument.
							if leadingColon {
								optVarAlts[form.optVar] = append(optVarAlts[form.optVar], ":")
								optargAlts = append(optargAlts, string(opt))
							} else {
								optVarAlts[form.optVar] = append(optVarAlts[form.optVar], "?")
								optargAlts = append(optargAlts, prevOptarg...)
							}
						}
						break // rest of cluster was the argument
					}
				}
				if !parsed {
					optargAlts = append(optargAlts, prevOptarg...)
					optVarAlts[form.optVar] = append(optVarAlts[form.optVar], "?")
				}
				optindAlts = append(optindAlts, strconv.Itoa(i+1))
			}
		}
	}
	assign("OPTARG", optargAlts)
	for v, alts := range optVarAlts {
		assign(v, alts)
	}
	assign("OPTIND", optindAlts)
}

// positionalSequences reconstructs the possible positional
// parameter lists from the per-position alternatives, bounded
// by the union cap (overflow is the overflow alternative as a
// one-element sequence, which getopts capture fails closed on).
func positionalSequences(vars map[string][]string) [][]string {
	max := maxPositional(vars)
	if max == 0 {
		return nil
	}
	seqs := [][]string{{}}
	for pos := 1; pos <= max; pos++ {
		alts, ok := rawAlternatives(vars, strconv.Itoa(pos))
		if !ok {
			alts = []string{""}
		}
		var next [][]string
		for _, seq := range seqs {
			for _, alt := range alts {
				next = append(next, append(append([]string{}, seq...), alt))
				if len(next) > maxUnionAlts {
					return [][]string{{overflowAlt}}
				}
			}
		}
		seqs = next
	}
	return seqs
}

var arrayAssignRe = regexp.MustCompile(`^([A-Za-z_][A-Za-z0-9_]*)(\+)?=$`)
var arrayElemAssignRe = regexp.MustCompile(`(?s)^([A-Za-z_][A-Za-z0-9_]*)\[([^\]]*)\](\+)?=(.*)$`)

// captureArrayAssignment records `a=(...)` / `a+=(...)`
// (including after declare/local/export) from the element
// segments that follow (review fix round 5 P3). Elements are
// stored under a[index] keys and the name holds their union,
// so ${a[0]}, ${a[1]} and ${a[@]} all resolve. Reports
// whether the segment was an array assignment.
func (s *captureState) captureArrayAssignment(idx int, seg segmentInfo, rest []string, vars map[string][]string, ctx *checkCtx, conditional bool) bool {
	toks := rest
	keyword := ""
	if len(toks) > 0 && assignmentKeywords[filepath.Base(toks[0])] {
		keyword = filepath.Base(toks[0])
		toks = toks[1:]
		for len(toks) > 0 && strings.HasPrefix(toks[0], "-") && toks[0] != "--" {
			toks = toks[1:]
		}
		if len(toks) > 0 && toks[0] == "--" {
			toks = toks[1:]
		}
	}
	if len(toks) == 0 || len(seg.sepsAfter) == 0 || seg.sepsAfter[0] != "(" {
		return false
	}
	m := arrayAssignRe.FindStringSubmatch(toks[0])
	if m == nil {
		return false
	}
	name, appendMode := m[1], m[2] == "+"
	// Collect element tokens from the following segments until
	// the closing paren at array depth.
	var elementToks []string
	if !(len(seg.sepsAfter) > 1 && seg.sepsAfter[1] == ")") {
		depth := 0
		for j := idx + 1; j < len(s.segs); j++ {
			for _, sep := range s.segs[j].sepsBefore {
				switch sep {
				case "(":
					depth++
				case ")":
					depth--
				}
			}
			if depth <= 0 {
				break
			}
			if s.skipSegs == nil {
				s.skipSegs = map[int]bool{}
			}
			s.skipSegs[j] = true
			if depth != 1 {
				continue // inside a substitution element
			}
			for _, tok := range s.segs[j].toks {
				if strings.HasSuffix(tok, "$") && !strings.HasSuffix(tok, "$$") &&
					!strings.HasSuffix(tok, `\$`) &&
					len(s.segs[j].sepsAfter) > 0 && s.segs[j].sepsAfter[0] == "(" {
					if outputs, arithmetic := substProducerOutputs(s.segs, j, vars, ctx, s.evalDepth); arithmetic {
						tok += "((0))"
					} else if len(outputs) > 0 {
						s.joinSeq++
						synthetic := "__orion_producer" + strconv.Itoa(s.joinSeq)
						setVarAlts(vars, synthetic, expandedOutputAlts(outputs, vars, ctx))
						tok = strings.TrimSuffix(tok, "$") + "${" + synthetic + "}"
					} else {
						tok += "(__orion_unknown__)"
					}
				}
				elementToks = append(elementToks, tok)
			}
		}
	}
	// Backtick element words split across tokens at their
	// spaces, and a glued backtick element follows a producer
	// element as its own token list (`a=( $(echo /tmp)`echo
	// " $HOME"` )`, round 12 P2): merge them back into whole
	// element words before sequencing.
	elementToks = mergeGluedBacktickWords(elementToks)
	// Element sequences, index-aware (review fix round 6 P3):
	// an explicit `[5]=$HOME` element lands at index 5 (its
	// value does not word-split), plain elements take the next
	// index after it, and unquoted plain elements word-split
	// into successive indices.
	base := 0
	if appendMode {
		for _, key := range arrayElementKeys(vars, name) {
			var n int
			if _, err := parseArrayIndex(key, name, &n); err == nil && n >= base {
				base = n + 1
			}
		}
	}
	// An empty array (`a=()`) records a placeholder a[0]="",
	// indistinguishable in vars from a=(""), so a marker
	// synthetic records emptiness: appending to an empty array
	// starts at index 0, not past the placeholder (round 11
	// P2). A marker that may or may not hold (conditional
	// emptying) unions both bases.
	bases := []int{base}
	if appendMode && base > 0 {
		if marker, ok := rawAlternatives(vars, emptyArrayMarker(name)); ok {
			empty, other := false, false
			for _, alt := range marker {
				if alt == "1" {
					empty = true
				} else {
					other = true
				}
			}
			if empty && other {
				bases = []int{0, base}
			} else if empty {
				bases = []int{0}
			}
		}
	}
	type arraySeq struct {
		elems  map[string]string
		next   int
		values []string
	}
	cloneSeq := func(seq arraySeq) arraySeq {
		elems := make(map[string]string, len(seq.elems))
		for k, v := range seq.elems {
			elems[k] = v
		}
		return arraySeq{elems: elems, next: seq.next,
			values: append([]string(nil), seq.values...)}
	}
	var seqs []arraySeq
	for _, b := range bases {
		seqs = append(seqs, arraySeq{elems: map[string]string{}, next: b})
	}
	overflow := false
	unknownIndex := false
	for _, tok := range elementToks {
		var next []arraySeq
		if m := explicitArrayElemRe.FindStringSubmatch(tok); m != nil {
			indexKeys, indexUnknown := arrayIndexAlternatives(m[1], vars, ctx)
			if indexUnknown {
				unknownIndex = true
			}
			var valueAlts []string
			if m[3] == "" {
				valueAlts = []string{""}
			} else {
				// An explicit element value is an assignment
				// value: no word-splitting, "$*" joins.
				valueAlts = s.assignmentValueAlts(m[3], vars, ctx)
			}
			for _, seq := range seqs {
				for _, key := range indexKeys {
					for _, value := range valueAlts {
						out := cloneSeq(seq)
						if m[2] == "+" {
							prev := out.elems[key]
							if prev == "" && appendMode {
								if alts, ok := rawAlternatives(vars, name+"["+key+"]"); ok && len(alts) > 0 {
									prev = alts[0]
								}
							}
							value = prev + value
						}
						out.elems[key] = value
						out.values = append(out.values, value)
						if n, err := strconv.Atoi(key); err == nil && n >= out.next {
							out.next = n + 1
						}
						next = append(next, out)
					}
				}
			}
		} else {
			for _, seq := range seqs {
				for _, fields := range argFieldLists(tok, vars, ctx) {
					out := cloneSeq(seq)
					for _, field := range fields {
						key := strconv.Itoa(out.next)
						out.elems[key] = field
						out.next++
						out.values = append(out.values, field)
					}
					next = append(next, out)
				}
			}
		}
		if len(next) > maxUnionAlts {
			overflow = true
			break
		}
		seqs = next
		// An element expansion's side effects run in
		// order and persist (`a=("${v:i++:1}")` increments
		// i, round 22 P2; the element segments are skipped
		// by the segment loop, so nothing recorded them).
		// Recorded after this element's value capture, so
		// the next element sees the updated state. An element
		// holding assignment-shaped code as data records
		// unioned (round 23 P3).
		s.recordParamAssigns(tok, vars, conditional || codeStringTok(tok) || codeDataTok(tok))
	}
	assign := func(key string, alts []string) {
		if conditional {
			unionVarAlts(vars, key, alts)
		} else {
			setVarAlts(vars, key, alts)
		}
		if keyword == "local" {
			s.markRestore(key)
		}
	}
	if overflow {
		assign(name, []string{overflowAlt})
		assign(name+"[0]", []string{overflowAlt})
		s.mirrorNamerefArray(vars, name, conditional)
		return true
	}
	var allAlts []string
	if appendMode {
		if prev, ok := rawAlternatives(vars, name); ok {
			allAlts = append(allAlts, prev...)
		}
	}
	keySet := map[string]bool{}
	for _, seq := range seqs {
		allAlts = append(allAlts, seq.values...)
		for key := range seq.elems {
			keySet[key] = true
		}
	}
	if unknownIndex {
		allAlts = append(allAlts, overflowAlt)
	}
	if len(allAlts) == 0 {
		allAlts = []string{""}
	}
	assign(name, allAlts)
	for key := range keySet {
		var alts []string
		for _, seq := range seqs {
			if v, ok := seq.elems[key]; ok {
				alts = append(alts, v)
			} else if appendMode {
				if prev, ok := rawAlternatives(vars, name+"["+key+"]"); ok {
					alts = append(alts, prev...)
				} else {
					alts = append(alts, "")
				}
			} else {
				alts = append(alts, "")
			}
		}
		if unknownIndex {
			alts = append(alts, overflowAlt)
		}
		assign(name+"["+key+"]", alts)
	}
	if unknownIndex {
		// The element lands at an index the checker cannot
		// name: fail closed on the bounded index range.
		for i := 0; i <= maxUnionAlts; i++ {
			key := name + "[" + strconv.Itoa(i) + "]"
			if _, ok := vars[key]; !ok {
				assign(key, []string{overflowAlt})
			}
		}
	}
	if !appendMode && !conditional {
		// Drop element keys the new array does not set.
		for _, key := range arrayAllElementKeys(vars, name) {
			inner := strings.TrimSuffix(strings.TrimPrefix(key, name+"["), "]")
			if !keySet[inner] && !unknownIndex {
				delete(vars, key)
			}
		}
		if len(keySet) == 0 {
			assign(name+"[0]", []string{""})
		}
	}
	// Record emptiness for a later append (see bases above):
	// a definite empty assignment marks it, any element or
	// append of elements clears it, a conditional assignment
	// unions the marker with its previous state.
	marker := ""
	if !appendMode && len(elementToks) == 0 {
		marker = "1"
	}
	if conditional {
		unionVarAlts(vars, emptyArrayMarker(name), []string{marker})
	} else if appendMode && len(elementToks) == 0 {
		// a+=() changes nothing, marker included.
	} else {
		setVarAlts(vars, emptyArrayMarker(name), []string{marker})
	}
	s.mirrorNamerefArray(vars, name, conditional)
	return true
}

// emptyArrayMarker is the synthetic variable recording whether
// an array is known empty (see captureArrayAssignment).
func emptyArrayMarker(name string) string {
	return "__orion_emptyarray_" + name
}

var explicitArrayElemRe = regexp.MustCompile(`(?s)^\[([^\]]+)\](\+)?=(.*)$`)

// arrayIndexAlternatives resolves an explicit array element
// index (`[5]`, `[$i]`, `[1+1]`, `[key]`) to the element keys
// it can name. An index that cannot be resolved statically
// reports unknown (the caller fails closed on the index range).
func arrayIndexAlternatives(index string, vars map[string][]string, ctx *checkCtx) (keys []string, unknown bool) {
	index = stripOuterQuotes(strings.TrimSpace(index))
	if index == "" {
		return nil, true
	}
	// Arithmetic form: digits, operators, $var or a bare
	// variable recorded with a numeric value.
	arithmetic := strings.ContainsAny(index, "0123456789$+-*/%()")
	if isVarName(index) {
		if alts, ok := rawAlternatives(vars, index); ok {
			arithmetic = true
			for _, alt := range alts {
				if _, err := strconv.Atoi(alt); err != nil {
					arithmetic = false
				}
			}
		}
	}
	if !arithmetic {
		return []string{index}, false // associative key
	}
	// Substitute variable references with their alternatives.
	exprs := []string{arithIncDecTransform(index)}
	for {
		var next []string
		changed := false
		for _, expr := range exprs {
			loc := evalVarRe.FindStringSubmatchIndex(expr)
			var name string
			var span [2]int
			if loc != nil {
				span = [2]int{loc[0], loc[1]}
				if loc[2] >= 0 {
					name = expr[loc[2]:loc[3]]
				} else {
					name = expr[loc[4]:loc[5]]
				}
			} else if m := regexp.MustCompile(`[A-Za-z_][A-Za-z0-9_]*`).FindStringIndex(expr); m != nil {
				span = [2]int{m[0], m[1]}
				name = expr[m[0]:m[1]]
			} else {
				next = append(next, expr)
				continue
			}
			changed = true
			alts, ok := rawAlternatives(vars, name)
			if !ok {
				return nil, true
			}
			for _, alt := range alts {
				if _, err := strconv.Atoi(alt); err != nil {
					return nil, true
				}
				next = append(next, expr[:span[0]]+"("+alt+")"+expr[span[1]:])
				if len(next) > maxUnionAlts {
					return nil, true
				}
			}
		}
		exprs = next
		if !changed {
			break
		}
	}
	for _, expr := range exprs {
		n, ok := evalArrayArithmetic(expr)
		if !ok || n < 0 {
			return nil, true
		}
		keys = append(keys, strconv.Itoa(n))
	}
	return dedupeAlts(keys), false
}

// evalArrayArithmetic evaluates a small integer arithmetic
// expression (array subscript, compound-assign value):
// + - * / % **, bitwise & | ^ ~, shifts, comparisons,
// logical && || !, ternary and comma, parentheses, unary
// signs, decimal/octal/hex literals (round 21 P2: the
// bitwise/shift compound assigns `i&=1` / `i|=1` used to
// resolve to unknown).
func evalArrayArithmetic(expr string) (int, bool) {
	pos := 0
	var parseExpr, parseTernary, parseFactor, parseAtom func() (int, bool)
	skip := func() {
		for pos < len(expr) && (expr[pos] == ' ' || expr[pos] == '\t') {
			pos++
		}
	}
	parseAtom = func() (int, bool) {
		skip()
		if pos >= len(expr) {
			return 0, false
		}
		if expr[pos] == '(' {
			pos++
			v, ok := parseExpr()
			skip()
			if !ok || pos >= len(expr) || expr[pos] != ')' {
				return 0, false
			}
			pos++
			return v, true
		}
		start := pos
		for pos < len(expr) && (isAllDigits(expr[start:pos+1]) ||
			expr[pos] == 'x' || expr[pos] == 'X' ||
			(expr[pos] >= 'a' && expr[pos] <= 'f') ||
			(expr[pos] >= 'A' && expr[pos] <= 'F')) {
			pos++
		}
		if start == pos {
			return 0, false
		}
		v, err := strconv.ParseInt(expr[start:pos], 0, 64)
		if err != nil {
			return 0, false
		}
		return int(v), true
	}
	parseFactor = func() (int, bool) {
		skip()
		if pos < len(expr) && strings.ContainsRune("-+~!", rune(expr[pos])) {
			op := expr[pos]
			pos++
			v, ok := parseFactor()
			if !ok {
				return 0, false
			}
			switch op {
			case '-':
				v = -v
			case '~':
				v = ^v
			case '!':
				if v == 0 {
					v = 1
				} else {
					v = 0
				}
			}
			return v, true
		}
		v, ok := parseAtom()
		if !ok {
			return 0, false
		}
		skip()
		if pos+1 < len(expr) && expr[pos] == '*' && expr[pos+1] == '*' {
			pos += 2
			exp, ok := parseFactor()
			if !ok || exp < 0 || exp > 30 {
				return 0, false
			}
			result := 1
			for i := 0; i < exp; i++ {
				result *= v
			}
			return result, true
		}
		return v, true
	}
	// parseBinary builds one left-associative precedence
	// level over next, for the operators in ops (longest
	// first, so `<<` wins over `<` and a lone `&`/`|` is
	// not the logical operator).
	parseBinary := func(next func() (int, bool), ops ...string) func() (int, bool) {
		return func() (int, bool) {
			v, ok := next()
			if !ok {
				return 0, false
			}
			for {
				skip()
				op := ""
				for _, cand := range ops {
					if !strings.HasPrefix(expr[pos:], cand) {
						continue
					}
					rest := expr[pos+len(cand):]
					if (cand == "&" || cand == "|") &&
						(strings.HasPrefix(rest, cand) || strings.HasPrefix(rest, "=")) {
						continue
					}
					if (cand == "<" || cand == ">") &&
						(strings.HasPrefix(rest, cand) || strings.HasPrefix(rest, "=")) {
						continue
					}
					if cand == "*" && strings.HasPrefix(rest, "*") {
						continue
					}
					op = cand
					break
				}
				if op == "" {
					return v, true
				}
				pos += len(op)
				rhs, ok := next()
				if !ok {
					return 0, false
				}
				switch op {
				case "*":
					v *= rhs
				case "/":
					if rhs == 0 {
						return 0, false
					}
					v /= rhs
				case "%":
					if rhs == 0 {
						return 0, false
					}
					v %= rhs
				case "+":
					v += rhs
				case "-":
					v -= rhs
				case "<<":
					if rhs < 0 || rhs > 62 {
						return 0, false
					}
					v <<= uint(rhs)
				case ">>":
					if rhs < 0 || rhs > 62 {
						return 0, false
					}
					v >>= uint(rhs)
				case "<":
					v = boolInt(v < rhs)
				case "<=":
					v = boolInt(v <= rhs)
				case ">":
					v = boolInt(v > rhs)
				case ">=":
					v = boolInt(v >= rhs)
				case "==":
					v = boolInt(v == rhs)
				case "!=":
					v = boolInt(v != rhs)
				case "&":
					v &= rhs
				case "^":
					v ^= rhs
				case "|":
					v |= rhs
				case "&&":
					v = boolInt(v != 0 && rhs != 0)
				case "||":
					v = boolInt(v != 0 || rhs != 0)
				}
			}
		}
	}
	parseTerm := parseBinary(parseFactor, "*", "/", "%")
	parseAdd := parseBinary(parseTerm, "+", "-")
	parseShift := parseBinary(parseAdd, "<<", ">>")
	parseRel := parseBinary(parseShift, "<=", ">=", "<", ">")
	parseEq := parseBinary(parseRel, "==", "!=")
	parseBitAnd := parseBinary(parseEq, "&")
	parseBitXor := parseBinary(parseBitAnd, "^")
	parseBitOr := parseBinary(parseBitXor, "|")
	parseLogAnd := parseBinary(parseBitOr, "&&")
	parseLogOr := parseBinary(parseLogAnd, "||")
	parseTernary = func() (int, bool) {
		cond, ok := parseLogOr()
		if !ok {
			return 0, false
		}
		skip()
		if pos >= len(expr) || expr[pos] != '?' {
			return cond, true
		}
		pos++
		whenTrue, ok := parseTernary()
		if !ok {
			return 0, false
		}
		skip()
		if pos >= len(expr) || expr[pos] != ':' {
			return 0, false
		}
		pos++
		whenFalse, ok := parseTernary()
		if !ok {
			return 0, false
		}
		if cond != 0 {
			return whenTrue, true
		}
		return whenFalse, true
	}
	parseExpr = func() (int, bool) {
		v, ok := parseTernary()
		if !ok {
			return 0, false
		}
		for {
			skip()
			if pos >= len(expr) || expr[pos] != ',' {
				return v, true
			}
			pos++
			v, ok = parseTernary()
			if !ok {
				return 0, false
			}
		}
	}
	v, ok := parseExpr()
	skip()
	return v, ok && pos == len(expr)
}

func boolInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

// parseArrayIndex parses the index out of an array element key.
func parseArrayIndex(key, name string, n *int) (int, error) {
	rest := strings.TrimPrefix(key, name+"[")
	rest = strings.TrimSuffix(rest, "]")
	v, err := strconv.Atoi(rest)
	*n = v
	return 1, err
}

// ---------------------------------------------------------------------
// Review fix round 6: call-time function re-checking.
// ---------------------------------------------------------------------

// varsSignature is a stable signature of the captured variable
// state, for function re-check cycle detection and memoisation.
func varsSignature(vars map[string][]string) string {
	keys := make([]string, 0, len(vars))
	for k := range vars {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var b strings.Builder
	for _, k := range keys {
		b.WriteString(k)
		b.WriteByte(0)
		b.WriteString(strings.Join(altsOfTokens(vars[k]), "\x01"))
		b.WriteByte(0)
	}
	return b.String()
}

func ctxSignature(ctx *checkCtx) string {
	if ctx == nil {
		return ""
	}
	var b strings.Builder
	b.WriteString(strings.Join(ctx.cwds, "\x01"))
	b.WriteByte(0)
	b.WriteString(strings.Join(ctx.oldPwds, "\x01"))
	keys := make([]string, 0, len(ctx.links))
	for k := range ctx.links {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		b.WriteByte(0)
		b.WriteString(k)
		b.WriteByte(1)
		b.WriteString(strings.Join(ctx.links[k], "\x01"))
	}
	return b.String()
}

// localNamesIn returns the variables a function body declares
// local/declare/typeset: their assignments do not propagate to
// the caller.
func localNamesIn(segs []segmentInfo) map[string]bool {
	names := map[string]bool{}
	for _, seg := range segs {
		cmd := segmentCommandToks(seg.toks)
		if len(cmd) == 0 {
			continue
		}
		switch filepath.Base(cmd[0]) {
		case "local", "declare", "typeset":
		default:
			continue
		}
		for _, tok := range cmd[1:] {
			if strings.HasPrefix(tok, "-") {
				continue
			}
			if m := varAssignmentRe.FindStringSubmatch(tok); m != nil {
				names[m[1]] = true
			} else if m := appendAssignmentRe.FindStringSubmatch(tok); m != nil {
				names[m[1]] = true
			} else if m := arrayElemAssignRe.FindStringSubmatch(tok); m != nil {
				names[m[1]] = true
			} else if isVarName(tok) {
				names[tok] = true
			}
		}
	}
	return names
}

func isPositionalName(name string) bool {
	if name == "@" || name == "*" {
		return true
	}
	_, err := strconv.Atoi(name)
	return err == nil
}

// blockedFunctionCall re-checks a statically-known function body
// at a call site with the call-time variable state (review fix
// round 6 P2): `eval 'f() { cat $x/.orion/config.json; }';
// x=$HOME; f` and the normally-defined form are refused, where
// checking the body only at the definition point (with pre-call
// values) waved them through. Assignment prefixes and split
// argument fields apply inside the body; assignments the body
// makes to globals propagate back to the caller (unioned when
// the call is conditional, dropped for a pipeline/subshell
// call); locals and positionals are restored.
func blockedFunctionCall(idx int, seg segmentInfo, capture *captureState, vars map[string][]string, ctx *checkCtx) bool {
	prefix, cmd := leadingPrefixAssignments(mergeGluedBacktickWords(seg.toks))
	if len(cmd) == 0 {
		return false
	}
	// The command word itself may expand to the function name
	// (`cmd=f; $cmd`, or a split `x="f arg"; $x`).
	type callForm struct {
		name string
		body functionBody
		args []string
	}
	var forms []callForm
	for _, fields := range argFieldLists(cmd[0], vars, ctx) {
		if len(fields) == 0 || strings.Contains(fields[0], "/") {
			continue
		}
		for _, body := range capture.funcs[fields[0]] {
			forms = append(forms, callForm{name: fields[0], body: body, args: fields[1:]})
		}
	}
	if len(forms) == 0 {
		return false
	}
	// Call arguments, redirections removed; a trailing bare $
	// opens a substitution whose producer segments follow.
	var args []string
	endsProducer := false
	for j := 1; j < len(cmd); j++ {
		tok := cmd[j]
		if j == len(cmd)-1 && strings.HasSuffix(tok, "$") &&
			!strings.HasSuffix(tok, "$$") &&
			len(seg.sepsAfter) > 0 && seg.sepsAfter[0] == "(" {
			tok = foldProducerWord(tok, capture.segs, idx, vars, ctx,
				capture.evalDepth, &capture.joinSeq)
			endsProducer = true
		}
		args = append(args, tok)
	}
	// Arguments after the producer (`f "$(echo /tmp)"
	// " $HOME"`, round 12 P2): glued and separate readings,
	// redirections removed from each.
	argReadings := [][]string{args}
	if endsProducer {
		argReadings = continuationArgReadings(capture.segs, idx,
			argReadings, vars, ctx, capture.evalDepth, &capture.joinSeq)
	}
	for ri, reading := range argReadings {
		var filtered []string
		for j := 0; j < len(reading); j++ {
			tok := reading[j]
			if tok == ">" || tok == ">>" || tok == "<" || tok == "<<" || tok == "<<<" {
				j++
				continue
			}
			if strings.HasPrefix(tok, ">") || strings.HasPrefix(tok, "<") {
				continue
			}
			filtered = append(filtered, tok)
		}
		argReadings[ri] = filtered
	}
	conditionalCall := hasSep(seg.sepsBefore, "&&") || hasSep(seg.sepsBefore, "||")
	pipelined := hasSep(seg.sepsBefore, "|") || hasSep(seg.sepsAfter, "|") ||
		hasSep(seg.sepsAfter, "&") || isCoprocSegment(seg)
	type outcome struct {
		vars     map[string][]string
		locals   map[string]bool
		subshell bool
		funcs    map[string][]functionBody
		traps    []trapAction
		ctx      *checkCtx
	}
	var outcomes []outcome
	for _, form := range forms {
		for _, readingArgs := range argReadings {
			body := form.body
			args := append(append([]string{}, form.args...), readingArgs...)
			callVars := snapshotVars(vars)
			// Argument fields expand against the caller's state;
			// assignment prefixes then apply inside the body.
			seqs, overflow := argFieldSequences(args, vars, ctx)
			if overflow {
				fields, maxLen := argFieldUnion(args, vars, ctx)
				seqs = nil
				for _, f := range fields {
					seq := make([]string, maxLen)
					for i := range seq {
						seq[i] = f
					}
					seqs = append(seqs, seq)
				}
			}
			setPositionalSequences(callVars, seqs, false, true)
			assigner := &captureState{}
			for _, a := range prefix {
				if a.append {
					assigner.appendValue(callVars, ctx, a.name, a.value, false)
				} else {
					assigner.assignValue(callVars, ctx, a.name, a.value, false)
				}
			}
			key := form.name + "\x00" + body.sig + "\x00" + varsSignature(callVars) +
				"\x00" + ctxSignature(ctx)
			if ctx.funcStack[key] {
				continue // recursion in the same state: already being checked
			}
			if memo, ok := ctx.funcMemo[key]; ok {
				outcomes = append(outcomes, outcome{
					vars: snapshotVars(memo), locals: localNamesIn(body.segs),
					subshell: body.subshell,
				})
				continue
			}
			if ctx.funcDepth >= 16 {
				return true // distinct-state recursion past the bound: fail closed
			}
			bodyCtx := ctx.clone()
			if bodyCtx.funcStack == nil {
				bodyCtx.funcStack = map[string]bool{}
			}
			bodyCtx.funcStack[key] = true
			bodyCtx.funcDepth++
			bodyCapture := newCaptureState(body.readAssoc, body.segs)
			bodyCapture.funcs = copyFuncs(capture.funcs)
			bodyCapture.namerefs = map[string]namerefInfo{}
			for k, v := range capture.namerefs {
				bodyCapture.namerefs[k] = v
			}
			bodyCapture.traps = append([]trapAction(nil), capture.traps...)
			bodyCapture.trapPropDepth = capture.trapPropDepth
			bodyCapture.expandVars = snapshotVars(callVars)
			bodyCapture.expandCtx = bodyCtx
			if checkSegments(body.segs, bodyCapture, callVars, bodyCtx) {
				return true
			}
			if ctx.funcMemo == nil {
				ctx.funcMemo = map[string]map[string][]string{}
			}
			ctx.funcMemo[key] = snapshotVars(callVars)
			outcomes = append(outcomes, outcome{
				vars: callVars, locals: localNamesIn(body.segs),
				subshell: body.subshell, funcs: bodyCapture.funcs,
				traps: bodyCapture.traps, ctx: bodyCtx,
			})
		}
	}
	if pipelined {
		return false // subshell call: nothing propagates back
	}
	// Propagate global assignments back, unioned across body
	// alternatives and with the pre-call value when the call
	// may not run.
	keys := map[string]bool{}
	for k := range vars {
		keys[k] = true
	}
	for _, o := range outcomes {
		for k := range o.vars {
			keys[k] = true
		}
	}
	for k := range keys {
		if isPositionalName(k) {
			continue
		}
		var alts []string
		changed := false
		for _, o := range outcomes {
			if o.subshell || o.locals[k] {
				if v, ok := vars[k]; ok {
					alts = append(alts, altsOfTokens(v)...)
				} else {
					alts = append(alts, unknownAlt)
				}
				continue
			}
			if v, ok := o.vars[k]; ok {
				alts = append(alts, altsOfTokens(v)...)
				if cur, curOK := vars[k]; !curOK ||
					strings.Join(altsOfTokens(cur), "\x00") != strings.Join(altsOfTokens(v), "\x00") {
					changed = true
				}
			} else {
				alts = append(alts, "") // unset in the body
				if _, curOK := vars[k]; curOK {
					changed = true
				}
			}
		}
		if !changed {
			continue
		}
		if conditionalCall {
			unionVarAlts(vars, k, alts)
		} else if len(outcomes) == 1 && !outcomes[0].subshell && !outcomes[0].locals[k] {
			if v, ok := outcomes[0].vars[k]; ok {
				vars[k] = append([]string(nil), v...)
			} else {
				delete(vars, k)
			}
		} else {
			setVarAlts(vars, k, alts)
		}
	}
	// Functions defined by the body and cwd/link changes
	// propagate too (unioned: the safe direction).
	for _, o := range outcomes {
		if o.subshell {
			continue
		}
		for _, trap := range o.traps {
			capture.addTrap(trap.code, trap.signal)
		}
		for name, bodies := range o.funcs {
			for _, body := range bodies {
				capture.registerFunction(name, body, false)
			}
		}
		if o.ctx != nil {
			for _, cwd := range o.ctx.cwds {
				ctx.addCwd(cwd)
			}
			for _, old := range o.ctx.oldPwds {
				ctx.addOldPwd(old)
			}
			if o.ctx.cwdOverflow {
				ctx.cwdOverflow = true
			}
			for link, targets := range o.ctx.links {
				for _, target := range targets {
					found := false
					for _, existing := range ctx.links[link] {
						if existing == target {
							found = true
						}
					}
					if !found {
						ctx.links[link] = append(ctx.links[link], target)
					}
				}
			}
		}
	}
	ctx.funcs = capture.funcs
	return false
}
