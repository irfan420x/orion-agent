package security

import (
	"os"
	"sort"
	"strconv"
	"strings"
	"unicode"
)

// Parameter-expansion operator forms (review fix round 3, M-F3
// P2): ${NAME:-word}, ${NAME-word}, ${NAME:=word}, ${NAME:+word},
// ${NAME:?word}, ${NAME%pat}, ${NAME#pat} and the bash forms
// (replacement, substring, case, indirect, array) used to be
// treated as an unresolvable variable and waved through, so
// `cd /tmp/work; cat ${PWD:-/tmp}/l/config.json` (l -> ~/.orion)
// reached the sensitive file even though the exact $PWD/${PWD}
// spellings were resolved. The expander below parses the
// operator forms for the shell-maintained variables
// ($PWD/$OLDPWD/$HOME) and for variables assigned earlier in the
// command, and returns every branch the shell could produce —
// the value branch AND the word branch for the default/assign
// operators, the word and empty branches for the alternate
// operators, the transformed value for %/# and the bash forms —
// so the operand checks run on all of them. Checking both
// branches over-approximates (a default word the shell would
// never take because the variable is set is still checked); that
// is the safe direction for a denylist and matches how assigned
// and shell-maintained $PWD values are both checked.
//
// A branch that cannot be resolved statically (an unassigned
// variable's value, a command substitution) is reported as
// unknown: read checks still run on the known branches and the
// unknown branch stays in the documented unresolvable-variable
// class, while write targets refuse an unknown branch outright
// (the existing fail-closed rule for unresolvable expansions).
// A malformed or over-bound expansion of a known variable, and
// an exotic form the expander cannot compute for a known
// variable, is failClosed: path operands refuse it rather than
// wave it through. The variant cross product is bounded
// (maxParamVariants); overflowing it is failClosed, like the
// glob and brace bounds.

const maxParamVariants = 64
const maxParamDepth = 8

// Quoted-region markers (review fix round 5): a double-quoted
// span in the word being expanded protects its expansion result
// from word-splitting at the use site (`cat "$x/..."` is one
// field however many spaces $x holds, `cat $x/...` splits).
// expandString wraps quoted-span variant text in these markers;
// expandParamVariants strips them, and the field-splitting entry
// point splits only outside them.
const quoteMarkStart = "\x00Q"
const quoteMarkEnd = "\x00q"

// homeSentinel is an opaque branch of $HOME's value, checked
// alongside the literal process home (F04). Capture shapes
// apply pattern operations to the expanded value — a
// substitution (`${a[@]/tmp/etc}`), a greedy trim
// (`${b##*/tmp/}` after an IFS=/ join), a glued suffix
// (`pre$*post`) or a retained quote from eval glue — and on
// the literal home those operations rewrite the home itself
// whenever its shape contains the pattern: with
// HOME=/tmp/<user> the substitution and the trim eat the
// home, with HOME=/srv/<user> the glued forms land in a
// sibling directory no rule names. Only HOME=/home/<user>
// survived, because the /home/<user> sensitive rule still
// matched the rewritten path. The sentinel contains no
// pattern a command can name (the NUL bytes), so operations
// on the surrounding text cannot rewrite it, and
// sentinelHomeSensitive recognises a tier-1 entry under it
// whatever shape the real home has. The literal branch is
// kept: transforms that genuinely depend on the home's
// spelling, and every non-sensitive use, are judged on it
// exactly as before. Checking both branches over-approximates
// in the safe direction, like the default/alternate operator
// branches above.
const homeSentinel = "/\x00orion-home\x00"
const homeSentinelCore = "\x00orion-home\x00"

// protectVariant re-wraps an operator result in quote
// markers when the value it derived from carried them (a
// slash-joined value, markSlashJoin in
// assignment_capture.go, round 16 P2): the operator matches
// on the stripped text, and the result keeps the joined
// value's protection from word-splitting at the use site,
// so `cat ${b#/tmp/}/...` under IFS=/ sees the recovered
// path whole like every other join separator.
func protectVariant(orig, text string) string {
	text = stripQuoteMarkers(text)
	if text != "" && strings.Contains(orig, quoteMarkStart) {
		return quoteMarkStart + text + quoteMarkEnd
	}
	return text
}

func stripQuoteMarkers(s string) string {
	if !strings.Contains(s, "\x00") {
		return s
	}
	s = strings.ReplaceAll(s, quoteMarkStart, "")
	return strings.ReplaceAll(s, quoteMarkEnd, "")
}

// ifsAlternatives returns the possible word-splitting
// delimiter sets in effect: one per recorded IFS alternative
// (empty IFS means no splitting), else the shell default.
// Alternatives are kept separate (round 9): unioning their
// characters into one set invents delimiters no alternative
// has — an IFS that may be a tab or the literal text $t would
// split on $ and t as well, mangling field indices — so
// splitting runs per alternative and the field lists union.
func ifsAlternatives(vars map[string][]string) []string {
	alts, ok := rawAlternatives(vars, "IFS")
	if !ok {
		return []string{" \t\n"}
	}
	var out []string
	seen := map[string]bool{}
	add := func(ifs string) {
		if !seen[ifs] {
			seen[ifs] = true
			out = append(out, ifs)
		}
	}
	for _, alt := range alts {
		if alt == unknownAlt || alt == overflowAlt ||
			strings.Contains(alt, "$IFS") || strings.Contains(alt, "${IFS") {
			add(" \t\n")
			continue
		}
		res := expandParamVariants(alt, vars, "", "")
		if res.unknown() || len(res.variants) == 0 {
			add(" \t\n")
			continue
		}
		for _, v := range res.variants {
			add(v.text)
		}
	}
	if len(out) == 0 {
		return []string{" \t\n"}
	}
	return out
}

// splitMarkedFields word-splits one expanded variant the way the
// shell splits an unquoted expansion (POSIX field splitting,
// review fix round 7): IFS whitespace (space/tab/newline in IFS)
// is ignored at the edges and collapses, while each
// non-whitespace IFS character — with any adjacent IFS
// whitespace — delimits a field, so leading and doubled
// non-whitespace delimiters produce empty fields
// (`x="/tmp::$HOME"; IFS=:; set -- $x` makes $2 empty and $3
// $HOME) and a trailing delimiter produces no extra field.
// Splitting happens only outside quoted regions (markers);
// literal word text is marked the same way, so a literal IFS
// character in the word (`set -- a:$HOME` under IFS=:) does not
// split. A quoted empty region is one empty field; an empty
// unquoted expansion is no fields.
func splitMarkedFields(text, ifs string) []string {
	if ifs == "" {
		if stripQuoteMarkers(text) == "" && !strings.Contains(text, quoteMarkStart) {
			return nil
		}
		return []string{stripQuoteMarkers(text)}
	}
	type item struct {
		c         byte
		protected bool
		anchor    bool // quoted region boundary: a field exists here
	}
	var items []item
	depth := 0
	for i := 0; i < len(text); {
		if strings.HasPrefix(text[i:], quoteMarkStart) {
			depth++
			items = append(items, item{anchor: true, protected: true})
			i += len(quoteMarkStart)
			continue
		}
		if strings.HasPrefix(text[i:], quoteMarkEnd) {
			if depth > 0 {
				depth--
			}
			items = append(items, item{anchor: true, protected: true})
			i += len(quoteMarkEnd)
			continue
		}
		items = append(items, item{c: text[i], protected: depth > 0})
		i++
	}
	isIFS := func(it item) bool {
		return !it.anchor && !it.protected && strings.ContainsRune(ifs, rune(it.c))
	}
	isWS := func(it item) bool {
		return isIFS(it) && (it.c == ' ' || it.c == '\t' || it.c == '\n')
	}
	i := 0
	for i < len(items) && isWS(items[i]) {
		i++
	}
	if i >= len(items) {
		return nil
	}
	var fields []string
	for {
		var cur strings.Builder
		for i < len(items) && !isIFS(items[i]) {
			if !items[i].anchor {
				cur.WriteByte(items[i].c)
			}
			i++
		}
		if i >= len(items) {
			fields = append(fields, cur.String())
			return fields
		}
		// One delimiter: a non-whitespace IFS character with
		// adjacent IFS whitespace, or an IFS-whitespace run
		// (which absorbs one following non-whitespace IFS
		// character and its adjacent whitespace).
		if isWS(items[i]) {
			for i < len(items) && isWS(items[i]) {
				i++
			}
			if i < len(items) && isIFS(items[i]) {
				i++
				for i < len(items) && isWS(items[i]) {
					i++
				}
			}
		} else {
			i++
			for i < len(items) && isWS(items[i]) {
				i++
			}
		}
		fields = append(fields, cur.String())
		if i >= len(items) {
			return fields
		}
	}
}

// paramVariant is one possible expansion of a word. anchored
// marks a variant derived from a shell-maintained value
// ($PWD/$OLDPWD, or the process $HOME): a write to it is judged
// like the equivalent relative/home target, not like a literal
// /home/... path (see destructiveTarget).
type paramVariant struct {
	text     string
	anchored bool
}

// paramResult is the outcome of expanding a word: the known
// variants, whether some branch is unknown (unknownOther, or
// unknownPwd when the only unknown is an unknown working
// directory behind $PWD — that branch is left to the sandbox
// like a bare relative operand after `cd $X`, while an unknown
// user variable in a write target is refused), and whether the
// expansion must fail closed.
type paramResult struct {
	variants     []paramVariant
	unknownOther bool
	unknownPwd   bool
	failClosed   bool
}

func (r paramResult) unknown() bool { return r.unknownOther || r.unknownPwd }

type paramExpander struct {
	vars   map[string][]string
	pwd    string
	oldpwd string
	// ownVars marks a cloned vars map this expansion may
	// mutate with arithmetic side effects, so a later
	// expansion in the same word sees an earlier one's
	// increment (`"${d[i++]} ${!d[i]}"`, round 20 P2)
	// without leaking into the caller's state.
	ownVars bool
	// chain is the stack of variables being resolved through
	// exact-reference alternatives ($a where a=$b, a nameref
	// stored as $target): following them iteratively keeps a
	// long nameref/alias chain resolvable instead of failing
	// open at the nesting-depth bound (round 8 P3), a cycle
	// stays unknown (bash errors, empty value), and past the
	// chain bound the expansion fails closed.
	chain []string
}

// expandParamVariants expands every $ expansion in s (exact and
// operator forms, nested) into its possible variants, with
// quoted-region markers stripped.
func expandParamVariants(s string, vars map[string][]string, pwd, oldpwd string) paramResult {
	e := &paramExpander{vars: vars, pwd: pwd, oldpwd: oldpwd}
	if hasArithSideEffectPattern(s) {
		e.vars = snapshotVars(vars)
		e.ownVars = true
	}
	res := e.expandString(s, 0)
	for i := range res.variants {
		res.variants[i].text = stripQuoteMarkers(res.variants[i].text)
	}
	res.variants = dedupeVariants(res.variants)
	return res
}

// expandParamVariantsFields is expandParamVariants plus
// word-splitting at the use site (review fix round 5): an
// unquoted expansion whose value contains IFS whitespace splits
// into fields, and every field is a possible operand
// (`x="/tmp $HOME"; cat $x/.orion/config.json` reads the second
// field). A quoted expansion does not split. Each returned
// variant is one field; a variant that splits to no fields
// contributes one empty variant.
func expandParamVariantsFields(s string, vars map[string][]string, pwd, oldpwd string) paramResult {
	e := &paramExpander{vars: vars, pwd: pwd, oldpwd: oldpwd}
	if hasArithSideEffectPattern(s) {
		e.vars = snapshotVars(vars)
		e.ownVars = true
	}
	res := e.expandString(s, 0)
	ifsAlts := ifsAlternatives(vars)
	var out []paramVariant
	for _, v := range res.variants {
		for _, ifs := range ifsAlts {
			fields := splitMarkedFields(v.text, ifs)
			if len(fields) == 0 {
				out = append(out, paramVariant{text: "", anchored: v.anchored})
				continue
			}
			for _, f := range fields {
				out = append(out, paramVariant{text: f, anchored: v.anchored})
			}
		}
		if len(out) > maxParamVariants {
			res.failClosed = true
			break
		}
	}
	res.variants = dedupeVariants(out)
	return res
}

// expandWordFieldLists expands a word into the field lists it
// can become after word-splitting (command position: an
// unquoted $x holding "rm -rf" is two words, a quoted "$x" is
// one; an empty unquoted expansion is no words at all).
func expandWordFieldLists(s string, vars map[string][]string, pwd, oldpwd string) (lists [][]string, failClosed bool) {
	e := &paramExpander{vars: vars, pwd: pwd, oldpwd: oldpwd}
	if hasArithSideEffectPattern(s) {
		e.vars = snapshotVars(vars)
		e.ownVars = true
	}
	res := e.expandString(s, 0)
	ifsAlts := ifsAlternatives(vars)
	seen := map[string]bool{}
	for _, v := range res.variants {
		for _, ifs := range ifsAlts {
			fields := splitMarkedFields(v.text, ifs)
			key := strings.Join(fields, "\x00")
			if !seen[key] {
				seen[key] = true
				lists = append(lists, fields)
			}
		}
	}
	return lists, res.failClosed
}

func dedupeVariants(in []paramVariant) []paramVariant {
	seen := map[paramVariant]bool{}
	out := in[:0]
	for _, v := range in {
		if seen[v] {
			continue
		}
		seen[v] = true
		out = append(out, v)
	}
	return out
}

// expandString expands s left to right, cross-multiplying the
// branches of each expansion it contains.
func (e *paramExpander) expandString(s string, depth int) paramResult {
	if depth > maxParamDepth {
		return paramResult{unknownOther: true}
	}
	res := paramResult{variants: []paramVariant{{text: ""}}}
	appendChunk := func(chunk paramResult) {
		res.unknownOther = res.unknownOther || chunk.unknownOther
		res.unknownPwd = res.unknownPwd || chunk.unknownPwd
		res.failClosed = res.failClosed || chunk.failClosed
		if len(chunk.variants) == 0 {
			// No known branch for this chunk: no complete
			// variant of the whole word is known.
			res.variants = nil
			return
		}
		if res.variants == nil {
			return
		}
		var next []paramVariant
		for _, cur := range res.variants {
			for _, add := range chunk.variants {
				next = append(next, paramVariant{
					text:     cur.text + add.text,
					anchored: cur.anchored || add.anchored,
				})
				if len(next) > maxParamVariants {
					res.failClosed = true
					res.variants = dedupeVariants(next)
					return
				}
			}
		}
		res.variants = dedupeVariants(next)
	}
	literal := func(text string) {
		appendChunk(paramResult{variants: []paramVariant{{text: text}}})
	}

	i := 0
	for i < len(s) {
		c := s[i]
		switch {
		case c == '\'':
			// Single-quoted span (only reachable inside a
			// ${...} word; the tokenizer strips outer quotes):
			// literal, no expansion.
			end := strings.IndexByte(s[i+1:], '\'')
			if end < 0 {
				literal(quoteMarkStart + s[i+1:] + quoteMarkEnd)
				i = len(s)
			} else {
				literal(quoteMarkStart + s[i+1:i+1+end] + quoteMarkEnd)
				i += end + 2
			}
		case c == '"':
			end := i + 1
			for end < len(s) && s[end] != '"' {
				if s[end] == '\\' && end+1 < len(s) {
					end++
				}
				end++
			}
			inner := s[i+1:]
			if end < len(s) {
				inner = s[i+1 : end]
				i = end + 1
			} else {
				i = len(s)
			}
			quoted := e.expandString(inner, depth+1)
			for j := range quoted.variants {
				quoted.variants[j].text = quoteMarkStart + quoted.variants[j].text + quoteMarkEnd
			}
			appendChunk(quoted)
		case c == '\\' && i+1 < len(s):
			if depth == 0 {
				// An escaped literal character does not
				// word-split (see splitMarkedFields).
				literal(quoteMarkStart + s[i+1:i+2] + quoteMarkEnd)
			} else {
				literal(s[i+1 : i+2])
			}
			i += 2
		case c == '`':
			// Command substitution: unresolvable branch
			// (the nested command is checked separately).
			end := strings.IndexByte(s[i+1:], '`')
			if end < 0 {
				i = len(s)
			} else {
				i += end + 2
			}
			appendChunk(paramResult{unknownOther: true})
		case c == '$' && i+1 < len(s) && s[i+1] == '{':
			content, width, ok := scanBraced(s[i:])
			if !ok {
				// Unterminated ${...}: shell syntax error;
				// refuse rather than guess where it ends.
				appendChunk(paramResult{failClosed: true})
				i = len(s)
				continue
			}
			appendChunk(e.expandBraced(content, depth))
			if e.ownVars {
				applyBracedArithSideEffects(content, e.vars, true)
				recordTokArithSideEffects(content, e.vars, true)
			}
			i += width
		case c == '$' && i+1 < len(s) && s[i+1] == '(':
			// Command / arithmetic substitution: skip the
			// balanced group; the value is unresolvable
			// here (nested command checked separately).
			width := scanParenGroup(s[i:])
			if e.ownVars && i+2 < len(s) && s[i+2] == '(' && width >= 5 {
				recordArithSideEffects(s[i+3:i+width-2], e.vars, true)
			}
			i += width
			appendChunk(paramResult{unknownOther: true})
		case c == '$' && i+1 < len(s) && isVarStart(s[i+1]):
			j := i + 1
			for j < len(s) && isVarNameChar(s[j]) {
				j++
			}
			appendChunk(e.varValues(s[i+1:j], depth))
			i = j
		case c == '$' && i+1 < len(s) && isSpecialVar(s[i+1]):
			appendChunk(e.specialValues(s[i+1], depth))
			i += 2
		default:
			// Literal run up to the next special character.
			j := i + 1
			for j < len(s) {
				if strings.ContainsRune("'\"\\`$", rune(s[j])) {
					break
				}
				j++
			}
			if depth == 0 {
				// Literal word text does not word-split:
				// only expansion results do (review fix
				// round 7; `set -- a:$HOME` under IFS=:
				// is one field).
				literal(quoteMarkStart + s[i:j] + quoteMarkEnd)
			} else {
				literal(s[i:j])
			}
			i = j
		}
	}
	return res
}

func isVarStart(c byte) bool {
	return c == '_' || (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z')
}

func isSpecialVar(c byte) bool {
	switch c {
	case '@', '*', '#', '?', '-', '$', '!', '0', '1', '2', '3', '4', '5', '6', '7', '8', '9':
		return true
	}
	return false
}

// scanBraced returns the content of the ${...} starting at s
// (s[0] == '$', s[1] == '{') and its total width. Nested ${...}
// increments the depth; quotes and backslash escapes inside are
// honoured so a quoted '}' does not close it. A plain '{' (a
// brace group in the word) does not nest, matching the shell.
func scanBraced(s string) (content string, width int, ok bool) {
	depth := 1
	var quote byte
	for i := 2; i < len(s); i++ {
		c := s[i]
		if quote == '\'' {
			if c == '\'' {
				quote = 0
			}
			continue
		}
		if c == '\\' && i+1 < len(s) {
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
		case c == '$' && i+1 < len(s) && s[i+1] == '{':
			depth++
			i++
		case c == '}':
			depth--
			if depth == 0 {
				return s[2:i], i + 1, true
			}
		}
	}
	return "", 0, false
}

// scanParenGroup returns the width of the $(...) starting at s.
func scanParenGroup(s string) int {
	depth := 0
	var quote byte
	for i := 1; i < len(s); i++ {
		c := s[i]
		if quote != 0 {
			if c == quote {
				quote = 0
			}
			continue
		}
		switch c {
		case '\'', '"':
			quote = c
		case '\\':
			i++
		case '(':
			depth++
		case ')':
			depth--
			if depth == 0 {
				return i + 1
			}
		}
	}
	return len(s)
}

// knownVar reports whether name's value is statically known in
// principle: shell-maintained, or assigned in the command.
func (e *paramExpander) knownVar(name string) bool {
	switch name {
	case "PWD", "OLDPWD", "HOME":
		return true
	}
	if _, ok := e.vars[name]; ok {
		return true
	}
	return len(arrayElementKeys(e.vars, name)) > 0
}

// arrayElementKeys returns the recorded numeric "name[index]"
// keys for an array variable, in index order (explicit-index
// assignment can land past the union bound: a=([100]=...)).
func arrayElementKeys(vars map[string][]string, name string) []string {
	var indices []int
	for key := range vars {
		if !strings.HasPrefix(key, name+"[") || !strings.HasSuffix(key, "]") {
			continue
		}
		inner := key[len(name)+1 : len(key)-1]
		if n, err := strconv.Atoi(inner); err == nil && n >= 0 {
			indices = append(indices, n)
		}
	}
	sort.Ints(indices)
	keys := make([]string, 0, len(indices))
	for _, n := range indices {
		keys = append(keys, name+"["+strconv.Itoa(n)+"]")
	}
	return keys
}

// arrayAllElementKeys returns every recorded element key of an
// array variable, numeric and associative.
func arrayAllElementKeys(vars map[string][]string, name string) []string {
	var keys []string
	for key := range vars {
		if strings.HasPrefix(key, name+"[") && strings.HasSuffix(key, "]") {
			keys = append(keys, key)
		}
	}
	sort.Strings(keys)
	return keys
}

// varValues returns the possible values of $name: the
// shell-maintained value for PWD/OLDPWD/HOME (for HOME, the
// process home, its opaque sentinel branch — see
// homeSentinel — and an assigned HOME are all possible, like
// assigned and shell-maintained $PWD), the recursively expanded
// assigned value, or unknown for an unassigned variable.
func (e *paramExpander) varValues(name string, depth int) paramResult {
	switch name {
	case "PWD":
		if e.pwd == "" {
			return paramResult{unknownPwd: true}
		}
		return paramResult{variants: []paramVariant{{text: e.pwd, anchored: true}}}
	case "OLDPWD":
		// "" is the unset value: a known possible branch.
		return paramResult{variants: []paramVariant{{text: e.oldpwd, anchored: true}}}
	case "HOME":
		var variants []paramVariant
		home, err := os.UserHomeDir()
		if err == nil && home != "" {
			variants = append(variants,
				paramVariant{text: home, anchored: true},
				paramVariant{text: homeSentinel, anchored: true})
		}
		if alts, ok := rawAlternatives(e.vars, "HOME"); ok {
			// Every assigned alternative (a conditional HOME
			// reassignment unions) is a possible branch, like
			// assigned and shell-maintained $PWD.
			res := paramResult{}
			for _, alt := range alts {
				if alt == home {
					continue
				}
				sub := e.altValues(alt, depth)
				variants = append(variants, sub.variants...)
				res.unknownOther = res.unknownOther || sub.unknownOther
				res.unknownPwd = res.unknownPwd || sub.unknownPwd
				res.failClosed = res.failClosed || sub.failClosed
			}
			if len(variants) == 0 {
				res.variants = nil
				return res
			}
			res.variants = dedupeVariants(variants)
			return res
		}
		if len(variants) == 0 {
			return paramResult{unknownOther: true}
		}
		return paramResult{variants: variants}
	}
	alts, ok := rawAlternatives(e.vars, name)
	if !ok {
		return paramResult{unknownOther: true}
	}
	// A union value (loop list, conditional reassignment,
	// positional parameters — assignment_capture.go) expands to
	// every alternative as a branch.
	res := paramResult{}
	for _, alt := range alts {
		sub := e.altValues(alt, depth)
		res.variants = append(res.variants, sub.variants...)
		res.unknownOther = res.unknownOther || sub.unknownOther
		res.unknownPwd = res.unknownPwd || sub.unknownPwd
		res.failClosed = res.failClosed || sub.failClosed
		if len(res.variants) > maxParamVariants {
			res.failClosed = true
			break
		}
	}
	res.variants = dedupeVariants(res.variants)
	return res
}

// altValues expands one alternative raw value. The overflow
// alternative (a union past its bound) fails closed; the unknown
// alternative expands as an unknown branch through its command
// substitution text.
func (e *paramExpander) altValues(alt string, depth int) paramResult {
	if alt == overflowAlt {
		return paramResult{failClosed: true}
	}
	if alt == "" {
		return paramResult{variants: []paramVariant{{text: ""}}}
	}
	// An exact-reference alternative ($name / ${name}: a plain
	// alias assignment or a nameref's stored $target) is
	// followed without consuming nesting depth, so a chain of
	// any realistic length resolves; a cycle is unknown and
	// an over-bound chain fails closed, never open.
	if name, ok := exactVarRef(alt); ok {
		if _, recorded := e.vars[name]; recorded ||
			name == "HOME" || name == "PWD" || name == "OLDPWD" {
			for _, seen := range e.chain {
				if seen == name {
					return paramResult{unknownOther: true}
				}
			}
			if len(e.chain) >= 64 {
				return paramResult{failClosed: true}
			}
			e.chain = append(e.chain, name)
			res := e.varValues(name, depth)
			e.chain = e.chain[:len(e.chain)-1]
			return res
		}
	}
	return e.expandString(alt, depth+1)
}

// exactVarRef reports whether alt is exactly $name,
// ${name} or an element reference ${name[sub]} (a nameref
// to an element stores the last form, `declare -n
// r='d[0]'`, round 19 P3), returning the recorded key.
func exactVarRef(alt string) (string, bool) {
	name := ""
	switch {
	case strings.HasPrefix(alt, "${") && strings.HasSuffix(alt, "}"):
		name = alt[2 : len(alt)-1]
	case strings.HasPrefix(alt, "$"):
		name = alt[1:]
	default:
		return "", false
	}
	if name == "" || !isVarStart(name[0]) {
		return "", false
	}
	base, tail := splitVarName(name)
	if tail == "" {
		return name, true
	}
	if sub, rest, ok := scanSubscript(tail); ok && rest == "" &&
		sub != "@" && sub != "*" {
		return base + "[" + sub + "]", true
	}
	return "", false
}

// specialValues handles $@ $* $# $? $- $$ $! $0-$9: the numeric
// and flag forms cannot contain a path separator, so a
// placeholder keeps the surrounding path checkable; positional
// parameters and $@/$* resolve against the statically-known
// values captured from `set --` / function calls
// (assignment_capture.go) and are unknown when none was captured.
func (e *paramExpander) specialValues(c byte, depth int) paramResult {
	switch c {
	case '#', '?', '$', '!':
		return paramResult{variants: []paramVariant{{text: "0"}}}
	case '-':
		return paramResult{variants: []paramVariant{{text: "x"}}}
	}
	if (c == '*' || c == '@') && depth > 0 {
		// Inside double quotes, a ${...} word or a stored
		// assignment value, "$*"/"$@" is one joined word
		// (round 8 P2): the separator is the first IFS
		// character (space when IFS is unset, none when
		// empty; bash "$@" joins with space, dash with the
		// IFS character, so both are possible). At the top
		// level of an unquoted word they stay separate
		// fields, below.
		res := paramResult{}
		for _, alt := range joinedPositionalAlts(e.vars, c == '@') {
			switch alt {
			case unknownAlt:
				res.unknownOther = true
			case overflowAlt:
				res.failClosed = true
			default:
				res.variants = append(res.variants, paramVariant{text: alt})
			}
		}
		res.variants = dedupeVariants(res.variants)
		return res
	}
	if _, ok := e.vars[string(c)]; ok {
		return e.varValues(string(c), depth)
	}
	return paramResult{unknownOther: true}
}

// expandBraced expands the content of one ${...}.
func (e *paramExpander) expandBraced(content string, depth int) paramResult {
	if content == "" {
		return paramResult{failClosed: true}
	}
	// ${#NAME} / ${#NAME[@]} / ${#@}: length (always numeric).
	if content[0] == '#' && len(content) > 1 {
		rest := content[1:]
		name, tail := splitVarName(rest)
		if name != "" && (tail == "" || isArraySubscript(tail)) {
			base := e.baseValues(name, depth)
			if len(base.variants) == 1 && !base.unknown() {
				return paramResult{variants: []paramVariant{
					{text: strconv.Itoa(len([]rune(stripQuoteMarkers(base.variants[0].text))))}}}
			}
			return paramResult{variants: []paramVariant{{text: "0"}}}
		}
	}
	if content == "#" {
		return paramResult{variants: []paramVariant{{text: "0"}}}
	}

	indirect := false
	rest := content
	if rest[0] == '!' && len(rest) > 1 && isVarStart(rest[1]) {
		indirect = true
		rest = rest[1:]
	}
	name, tail := splitVarName(rest)
	if name == "" {
		// ${...} with no parseable name: malformed.
		return paramResult{failClosed: true}
	}
	// Array subscript: ${x[0]}, ${x[@]}, ${x[*]} — captured
	// array elements live under "name[index]" keys and the
	// name itself holds the union of all elements, so ${x[@]}
	// and a scalar assignment's ${x[0]} both resolve through
	// the name; a numeric subscript resolves its element key
	// (empty when the array has no such element), and a
	// computed subscript unions every element. ${!prefix*}
	// (names list) is unresolvable.
	subscript := ""
	hasSubscript := false
	if strings.HasPrefix(tail, "[") {
		end := strings.IndexByte(tail, ']')
		if end < 0 {
			return paramResult{failClosed: e.knownVar(name), unknownOther: !e.knownVar(name)}
		}
		subscript = tail[1:end]
		hasSubscript = true
		if indirect && (subscript == "@" || subscript == "*") {
			return paramResult{unknownOther: true}
		}
		tail = tail[end+1:]
	} else if indirect && (strings.HasPrefix(tail, "*") || strings.HasPrefix(tail, "@")) &&
		len(tail) == 1 {
		return paramResult{unknownOther: true} // ${!prefix*} names list
	}

	var base paramResult
	switch {
	case hasSubscript && subscript != "@" && subscript != "*" && isAllDigits(subscript):
		if _, ok := e.vars[name+"["+subscript+"]"]; ok {
			base = e.varValues(name+"["+subscript+"]", depth)
		} else if len(arrayAllElementKeys(e.vars, name)) > 0 {
			base = paramResult{variants: []paramVariant{{text: ""}}}
		} else {
			base = e.baseValues(name, depth)
		}
	case hasSubscript && subscript != "@" && subscript != "*":
		if _, ok := e.vars[name+"["+subscript+"]"]; ok {
			base = e.varValues(name+"["+subscript+"]", depth)
		} else if keys := arrayAllElementKeys(e.vars, name); len(keys) > 0 {
			base = paramResult{variants: []paramVariant{{text: ""}}}
			for _, key := range keys {
				sub := e.varValues(key, depth)
				base.variants = append(base.variants, sub.variants...)
				base.unknownOther = base.unknownOther || sub.unknownOther
				base.unknownPwd = base.unknownPwd || sub.unknownPwd
				base.failClosed = base.failClosed || sub.failClosed
			}
			base.variants = dedupeVariants(base.variants)
		} else {
			base = e.baseValues(name, depth)
		}
	default:
		if (name == "*" || name == "@") && tail != "" {
			// ${*:-word} and friends operate on the joined
			// positional parameters, even unquoted.
			base = e.specialValues(name[0], depth+1)
		} else {
			base = e.baseValues(name, depth)
		}
	}
	if indirect {
		base = e.indirectValues(base, depth)
	}
	if tail == "" {
		return base
	}
	if hasSubscript && (subscript == "@" || subscript == "*") &&
		!indirect && isArraySliceTail(tail) {
		// ${a[@]:1} slices the element sequence, it does
		// not substring each element (round 15 P2): the
		// direct-operand reading is the union of the
		// sliced elements. Sequence contexts (array copy,
		// set --) go through wholeArrayFieldLists.
		return e.arraySliceValues(name, tail, depth)
	}
	known := e.knownVar(name) || indirect && len(base.variants) > 0

	// Default / assign / alternate / error operators.
	for _, op := range []string{":-", ":=", ":+", ":?", "-", "=", "+", "?"} {
		if !strings.HasPrefix(tail, op) {
			continue
		}
		word := tail[len(op):]
		switch op {
		case ":-", "-", ":=", "=":
			// Both branches: the value and the word.
			w := e.expandString(word, depth+1)
			return paramResult{
				variants:     dedupeVariants(append(append([]paramVariant{}, base.variants...), w.variants...)),
				unknownOther: base.unknownOther || w.unknownOther,
				unknownPwd:   base.unknownPwd || w.unknownPwd,
				failClosed:   base.failClosed || w.failClosed,
			}
		case ":+", "+":
			// The word, or empty when unset/null. The base
			// value itself is never the result, and an
			// unknown base does not add a branch.
			w := e.expandString(word, depth+1)
			return paramResult{
				variants:     dedupeVariants(append(append([]paramVariant{}, w.variants...), paramVariant{text: ""})),
				unknownOther: w.unknownOther,
				unknownPwd:   w.unknownPwd,
				failClosed:   w.failClosed,
			}
		case ":?", "?":
			// The value, or the shell errors out; the word
			// is a message, not a path.
			return base
		}
	}

	// Prefix/suffix removal: ${NAME#pat} ${NAME##pat}
	// ${NAME%pat} ${NAME%%pat}.
	for _, op := range []string{"##", "%%", "#", "%"} {
		if !strings.HasPrefix(tail, op) {
			continue
		}
		pat := e.expandString(tail[len(op):], depth+1)
		if pat.unknown() || len(pat.variants) == 0 {
			if known {
				return paramResult{failClosed: true}
			}
			return paramResult{unknownOther: true}
		}
		var out []paramVariant
		for _, v := range base.variants {
			for _, p := range pat.variants {
				if hasExtglob(p.text) {
					return paramResult{failClosed: known, unknownOther: !known}
				}
				out = append(out, paramVariant{
					text: protectVariant(v.text, trimPattern(
						stripQuoteMarkers(v.text), stripQuoteMarkers(p.text), op)),
					anchored: v.anchored,
				})
			}
		}
		return paramResult{variants: dedupeVariants(out),
			unknownOther: base.unknownOther, unknownPwd: base.unknownPwd,
			failClosed: base.failClosed || pat.failClosed}
	}

	switch tail[0] {
	case '/':
		return e.expandReplacement(base, tail, known, depth)
	case ':':
		return e.expandSubstring(base, tail[1:], known, depth)
	case '^', ',':
		return e.expandCase(base, tail, known, depth)
	case '@':
		return e.expandTransform(base, tail, known)
	}
	// Unrecognised operator: fail closed for a known variable,
	// unknown for an unassigned one.
	return paramResult{failClosed: known, unknownOther: !known}
}

// arraySliceValues returns the union of the elements a
// whole-array slice ${name[@]:offset[:length]} can produce
// as a direct operand: the offset counts index values for
// an indexed array (negative counts back from past the
// largest index), the length caps the count, and an
// associative array's unknown iteration order unions every
// element that could fall in the slice. Element values
// expand through altValues, so nesting stays depth-bounded.
func (e *paramExpander) arraySliceValues(name, tail string, depth int) paramResult {
	parts := splitTopLevel(tail[1:], ':')
	if len(parts) > 2 {
		return paramResult{failClosed: e.knownVar(name), unknownOther: !e.knownVar(name)}
	}
	offset, ok := e.arithValue(parts[0], depth)
	if !ok {
		// A variable offset with several recorded values
		// is still resolvable as a union of slices.
		if offsets, resolved := arithAlternatives(parts[0], e.vars); resolved {
			res := paramResult{}
			for _, off := range offsets {
				sub := e.arraySliceValues(name,
					":"+strconv.Itoa(off)+tail[1+len(parts[0]):], depth)
				res.variants = append(res.variants, sub.variants...)
				res.unknownOther = res.unknownOther || sub.unknownOther
				res.unknownPwd = res.unknownPwd || sub.unknownPwd
				res.failClosed = res.failClosed || sub.failClosed
			}
			res.variants = dedupeVariants(res.variants)
			return res
		}
		return paramResult{failClosed: e.knownVar(name), unknownOther: !e.knownVar(name)}
	}
	length, hasLength := 0, false
	if len(parts) == 2 {
		length, ok = e.arithValue(parts[1], depth)
		if !ok || length < 0 {
			return paramResult{failClosed: e.knownVar(name), unknownOther: !e.knownVar(name)}
		}
		hasLength = true
	}
	// Element keys and indices, mirroring
	// arrayElementSequences without the capture layer.
	keys := arrayElementKeys(e.vars, name)
	assoc := false
	if len(keys) == 0 {
		keys = arrayAllElementKeys(e.vars, name)
		assoc = len(keys) > 0
	}
	type element struct {
		index int
		alts  []string
	}
	var elements []element
	emptyDefinite := false
	if marker, recorded := rawAlternatives(e.vars, emptyArrayMarker(name)); recorded {
		definite, possible := true, false
		for _, alt := range marker {
			if alt == "1" {
				possible = true
			} else {
				definite = false
			}
		}
		emptyDefinite = definite && possible
	}
	if emptyDefinite {
		keys = nil
		assoc = false
	}
	for _, key := range keys {
		alts, _ := rawAlternatives(e.vars, key)
		idx := len(elements)
		if !assoc {
			if n, err := strconv.Atoi(key[len(name)+1 : len(key)-1]); err == nil {
				idx = n
			}
		}
		elements = append(elements, element{index: idx, alts: alts})
	}
	if len(elements) == 0 && !emptyDefinite {
		alts, recorded := rawAlternatives(e.vars, name)
		if !recorded {
			if name == "HOME" || name == "PWD" || name == "OLDPWD" {
				elements = []element{{index: 0, alts: []string{"$" + name}}}
			} else {
				return paramResult{unknownOther: true}
			}
		} else {
			resolved := false
			for _, alt := range alts {
				if !strings.HasPrefix(alt, "$") {
					continue
				}
				target := strings.TrimSuffix(strings.TrimPrefix(
					strings.TrimPrefix(alt, "${"), "$"), "}")
				if !isVarName(target) || target == name {
					continue
				}
				tkeys := arrayElementKeys(e.vars, target)
				tassoc := false
				if len(tkeys) == 0 {
					tkeys = arrayAllElementKeys(e.vars, target)
					tassoc = len(tkeys) > 0
				}
				if len(tkeys) == 0 {
					continue
				}
				assoc = tassoc
				for _, key := range tkeys {
					talts, _ := rawAlternatives(e.vars, key)
					idx := len(elements)
					if !assoc {
						if n, err := strconv.Atoi(key[len(target)+1 : len(key)-1]); err == nil {
							idx = n
						}
					}
					elements = append(elements, element{index: idx, alts: talts})
				}
				resolved = true
				break
			}
			if !resolved {
				elements = []element{{index: 0, alts: alts}}
			}
		}
	}
	// Select the sliced elements.
	var kept []element
	if assoc {
		start := offset - 1
		if offset < 0 {
			start = len(elements) + offset
		}
		if start < 0 {
			start = 0
		}
		count := len(elements) - start
		if count < 0 {
			count = 0
		}
		if hasLength && length < count {
			count = length
		}
		if count > 0 {
			kept = elements // any element could fall in the slice
		}
	} else {
		start := offset
		if offset < 0 {
			maxIndex := -1
			if len(elements) > 0 {
				maxIndex = elements[len(elements)-1].index
			}
			start = maxIndex + 1 + offset
		}
		for _, elem := range elements {
			if elem.index >= start {
				kept = append(kept, elem)
			}
		}
		if hasLength && length < len(kept) {
			kept = kept[:length]
		}
	}
	res := paramResult{}
	for _, elem := range kept {
		for _, alt := range elem.alts {
			sub := e.altValues(alt, depth)
			res.variants = append(res.variants, sub.variants...)
			res.unknownOther = res.unknownOther || sub.unknownOther
			res.unknownPwd = res.unknownPwd || sub.unknownPwd
			res.failClosed = res.failClosed || sub.failClosed
			if len(res.variants) > maxParamVariants {
				res.failClosed = true
			}
		}
	}
	if len(res.variants) == 0 && !res.unknown() && !res.failClosed {
		res.variants = []paramVariant{{text: ""}}
	}
	res.variants = dedupeVariants(res.variants)
	return res
}

// baseValues is varValues for a braced name, including special
// parameters (${1}, ${@}, ...).
func (e *paramExpander) baseValues(name string, depth int) paramResult {
	if len(name) == 1 && isSpecialVar(name[0]) && !isVarStart(name[0]) {
		return e.specialValues(name[0], depth)
	}
	if name[0] >= '0' && name[0] <= '9' {
		// Positional ${10} etc.: known only when captured.
		if _, ok := e.vars[name]; !ok {
			return paramResult{unknownOther: true}
		}
	}
	return e.varValues(name, depth)
}

// indirectValues resolves ${!name}: name's value is the name of
// the variable whose value is the result.
func (e *paramExpander) indirectValues(base paramResult, depth int) paramResult {
	var out []paramVariant
	res := paramResult{unknownOther: base.unknownOther, unknownPwd: base.unknownPwd,
		failClosed: base.failClosed}
	for _, v := range base.variants {
		target := strings.TrimSpace(stripQuoteMarkers(v.text))
		if target == "" || !(isVarStart(target[0]) || target[0] >= '0' && target[0] <= '9') ||
			strings.IndexFunc(target, func(r rune) bool {
				return !isVarNameChar(byte(r))
			}) >= 0 {
			res.unknownOther = true
			continue
		}
		sub := e.varValues(target, depth+1)
		out = append(out, sub.variants...)
		res.unknownOther = res.unknownOther || sub.unknownOther
		res.unknownPwd = res.unknownPwd || sub.unknownPwd
		res.failClosed = res.failClosed || sub.failClosed
	}
	res.variants = dedupeVariants(out)
	return res
}

// splitVarName splits a leading variable name (or special
// parameter) from the operator tail.
func splitVarName(s string) (name, tail string) {
	if s == "" {
		return "", ""
	}
	if isVarStart(s[0]) {
		j := 1
		for j < len(s) && isVarNameChar(s[j]) {
			j++
		}
		return s[:j], s[j:]
	}
	if s[0] >= '0' && s[0] <= '9' {
		j := 0
		for j < len(s) && s[j] >= '0' && s[j] <= '9' {
			j++
		}
		return s[:j], s[j:]
	}
	if isSpecialVar(s[0]) {
		return s[:1], s[1:]
	}
	return "", s
}

func isArraySubscript(s string) bool {
	return strings.HasPrefix(s, "[") && strings.HasSuffix(s, "]")
}

// hasExtglob reports whether a pattern uses bash extglob syntax
// (+(...), *(...), ?(...), @(...), !(...)), which the glob
// matcher does not implement.
func hasExtglob(pat string) bool {
	for i := 0; i+1 < len(pat); i++ {
		if pat[i+1] == '(' {
			switch pat[i] {
			case '+', '*', '?', '@', '!':
				return true
			}
		}
	}
	return false
}

// trimPattern applies ${value#pat} / ## / % / %%: remove the
// shortest (or longest, doubled operator) prefix/suffix matching
// the glob pattern. Pattern matching here is not pathname
// expansion: '*' matches '/' too.
func trimPattern(value, pat, op string) string {
	runes := []rune(value)
	switch op {
	case "#", "##":
		best := -1
		for n := 0; n <= len(runes); n++ {
			if shellGlobMatch(pat, string(runes[:n])) {
				if op == "#" {
					return string(runes[n:])
				}
				best = n
			}
		}
		if best >= 0 {
			return string(runes[best:])
		}
	case "%", "%%":
		best := -1
		for n := 0; n <= len(runes); n++ {
			if shellGlobMatch(pat, string(runes[n:])) {
				if op == "%%" {
					return string(runes[:n])
				}
				best = n // keep the last (shortest suffix) match
			}
		}
		if best >= 0 {
			return string(runes[:best])
		}
	}
	return value
}

// expandReplacement handles bash ${NAME/pat/repl},
// ${NAME//pat/repl} and the anchored /#pat/ /%pat/ forms.
func (e *paramExpander) expandReplacement(base paramResult, tail string, known bool, depth int) paramResult {
	rest := tail[1:]
	global := false
	if strings.HasPrefix(rest, "/") {
		global = true
		rest = rest[1:]
	}
	anchor := byte(0)
	if strings.HasPrefix(rest, "#") || strings.HasPrefix(rest, "%") {
		anchor = rest[0]
		rest = rest[1:]
	}
	patText, replText := rest, ""
	if i := replacementSlash(rest); i >= 0 {
		patText, replText = rest[:i], rest[i+1:]
	}
	pat := e.expandString(patText, depth+1)
	repl := e.expandString(replText, depth+1)
	if pat.unknown() || repl.unknown() || len(pat.variants) == 0 || len(repl.variants) == 0 {
		if known {
			return paramResult{failClosed: true}
		}
		return paramResult{unknownOther: true}
	}
	var out []paramVariant
	for _, v := range base.variants {
		for _, p := range pat.variants {
			if hasExtglob(p.text) {
				return paramResult{failClosed: known, unknownOther: !known}
			}
			for _, r := range repl.variants {
				results := replacePattern(stripQuoteMarkers(v.text),
					stripQuoteMarkers(p.text), stripQuoteMarkers(r.text), global, anchor)
				if results == nil {
					return paramResult{failClosed: true} // over the variant bound
				}
				for _, text := range results {
					out = append(out, paramVariant{
						text: protectVariant(v.text, text), anchored: v.anchored})
					if len(out) > maxParamVariants {
						return paramResult{failClosed: true}
					}
				}
			}
		}
	}
	return paramResult{variants: dedupeVariants(out),
		unknownOther: base.unknownOther, unknownPwd: base.unknownPwd,
		failClosed: base.failClosed}
}

// replacementSlash finds the '/' separating pattern from
// replacement, skipping nested ${...}, brackets and escapes.
func replacementSlash(s string) int {
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case '\\':
			i++
		case '$':
			if i+1 < len(s) && s[i+1] == '{' {
				if _, width, ok := scanBraced(s[i:]); ok {
					i += width - 1
				}
			}
		case '[':
			if br, ok := parseBracket(s, i); ok {
				i = br.end - 1
			}
		case '/':
			return i
		}
	}
	return -1
}

// replacePattern returns the possible results of a pattern
// replacement. A literal pattern replaces exactly; a glob
// pattern over-approximates with every substring match replaced
// (bounded; nil when over the bound).
func replacePattern(value, pat, repl string, global bool, anchor byte) []string {
	if !hasGlobMeta(pat) {
		switch {
		case anchor == '#':
			if strings.HasPrefix(value, pat) {
				return []string{repl + value[len(pat):]}
			}
			return []string{value}
		case anchor == '%':
			if strings.HasSuffix(value, pat) {
				return []string{value[:len(value)-len(pat)] + repl}
			}
			return []string{value}
		case global:
			return []string{strings.ReplaceAll(value, pat, repl)}
		default:
			return []string{strings.Replace(value, pat, repl, 1)}
		}
	}
	runes := []rune(value)
	var out []string
	seen := map[string]bool{}
	add := func(s string) bool {
		if !seen[s] {
			seen[s] = true
			out = append(out, s)
		}
		return len(out) <= maxParamVariants
	}
	if !add(value) {
		return nil
	}
	for i := 0; i <= len(runes); i++ {
		if anchor == '#' && i != 0 {
			break
		}
		for j := i; j <= len(runes); j++ {
			if anchor == '%' && j != len(runes) {
				continue
			}
			if j == i && pat != "" && !shellGlobMatch(pat, "") {
				continue
			}
			if !shellGlobMatch(pat, string(runes[i:j])) {
				continue
			}
			candidate := string(runes[:i]) + repl + string(runes[j:])
			if global && j > i {
				// Also the replace-everywhere reading:
				// apply the same span replacement to the
				// remainder repeatedly is complex; the
				// single-span candidates plus the value
				// itself over-approximate the check.
				candidate = replaceAllSpans(runes, pat, repl)
			}
			if !add(candidate) {
				return nil
			}
			if anchor != 0 {
				// Anchored: only spans at the anchor count.
				continue
			}
		}
	}
	return out
}

// replaceAllSpans replaces every non-overlapping longest glob
// match in runes with repl (the bash // reading).
func replaceAllSpans(runes []rune, pat, repl string) string {
	var b strings.Builder
	for i := 0; i < len(runes); {
		best := -1
		for j := i + 1; j <= len(runes); j++ {
			if shellGlobMatch(pat, string(runes[i:j])) {
				best = j
			}
		}
		if best > i {
			b.WriteString(repl)
			i = best
		} else {
			b.WriteRune(runes[i])
			i++
		}
	}
	return b.String()
}

// expandSubstring handles bash ${NAME:offset[:length]}.
func (e *paramExpander) expandSubstring(base paramResult, expr string, known bool, depth int) paramResult {
	parts := splitTopLevel(expr, ':')
	if len(parts) > 2 {
		if known {
			return paramResult{failClosed: true}
		}
		return paramResult{unknownOther: true}
	}
	offset, ok := e.arithValue(parts[0], depth)
	if !ok {
		if known {
			return paramResult{failClosed: true}
		}
		return paramResult{unknownOther: true}
	}
	length, hasLength := 0, false
	if len(parts) == 2 {
		length, ok = e.arithValue(parts[1], depth)
		if !ok {
			if known {
				return paramResult{failClosed: true}
			}
			return paramResult{unknownOther: true}
		}
		hasLength = true
	}
	var out []paramVariant
	for _, v := range base.variants {
		runes := []rune(stripQuoteMarkers(v.text))
		start := offset
		if start < 0 {
			start = len(runes) + start
		}
		if start < 0 {
			start = 0
		}
		if start > len(runes) {
			start = len(runes)
		}
		end := len(runes)
		if hasLength {
			if length >= 0 {
				end = start + length
			} else {
				end = len(runes) + length
			}
			if end > len(runes) {
				end = len(runes)
			}
			if end < start {
				end = start
			}
		}
		out = append(out, paramVariant{
			text: protectVariant(v.text, string(runes[start:end])), anchored: v.anchored})
	}
	return paramResult{variants: dedupeVariants(out),
		unknownOther: base.unknownOther, unknownPwd: base.unknownPwd,
		failClosed: base.failClosed}
}

// splitTopLevel splits s on sep outside nested ${...} and
// parentheses.
func splitTopLevel(s string, sep byte) []string {
	var parts []string
	depth := 0
	start := 0
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case '$':
			if i+1 < len(s) && s[i+1] == '{' {
				if _, width, ok := scanBraced(s[i:]); ok {
					i += width - 1
				}
			}
		case '(':
			depth++
		case ')':
			depth--
		default:
			if s[i] == sep && depth == 0 {
				parts = append(parts, s[start:i])
				start = i + 1
			}
		}
	}
	return append(parts, s[start:])
}

// arithValue evaluates a small integer arithmetic expression
// (offset/length): literals, + - * / % and parentheses, $var
// expansions, and bare names assigned a numeric value in the
// command. Anything else is not ok.
func (e *paramExpander) arithValue(expr string, depth int) (int, bool) {
	expanded := e.expandString(strings.TrimSpace(expr), depth+1)
	if expanded.unknown() || expanded.failClosed || len(expanded.variants) != 1 {
		return 0, false
	}
	text := arithIncDecTransform(expanded.variants[0].text)
	// Bare names in arithmetic refer to variables.
	var b strings.Builder
	for i := 0; i < len(text); {
		if isVarStart(text[i]) {
			j := i + 1
			for j < len(text) && isVarNameChar(text[j]) {
				j++
			}
			alts, ok := rawAlternatives(e.vars, text[i:j])
			if !ok || len(alts) != 1 {
				return 0, false
			}
			b.WriteString(alts[0])
			i = j
			continue
		}
		b.WriteByte(text[i])
		i++
	}
	p := &arithParser{s: b.String()}
	v, ok := p.parseExpr()
	if !ok {
		return 0, false
	}
	p.skipSpace()
	return v, p.i == len(p.s)
}

type arithParser struct {
	s string
	i int
}

func (p *arithParser) skipSpace() {
	for p.i < len(p.s) && (p.s[p.i] == ' ' || p.s[p.i] == '\t') {
		p.i++
	}
}

func (p *arithParser) parseExpr() (int, bool) {
	v, ok := p.parseTerm()
	if !ok {
		return 0, false
	}
	for {
		p.skipSpace()
		if p.i >= len(p.s) || (p.s[p.i] != '+' && p.s[p.i] != '-') {
			return v, true
		}
		op := p.s[p.i]
		p.i++
		rhs, ok := p.parseTerm()
		if !ok {
			return 0, false
		}
		if op == '+' {
			v += rhs
		} else {
			v -= rhs
		}
	}
}

func (p *arithParser) parseTerm() (int, bool) {
	v, ok := p.parseFactor()
	if !ok {
		return 0, false
	}
	for {
		p.skipSpace()
		if p.i >= len(p.s) || (p.s[p.i] != '*' && p.s[p.i] != '/' && p.s[p.i] != '%') {
			return v, true
		}
		op := p.s[p.i]
		p.i++
		rhs, ok := p.parseFactor()
		if !ok || rhs == 0 && op != '*' {
			return 0, false
		}
		switch op {
		case '*':
			v *= rhs
		case '/':
			v /= rhs
		case '%':
			v %= rhs
		}
	}
}

func (p *arithParser) parseFactor() (int, bool) {
	p.skipSpace()
	if p.i >= len(p.s) {
		return 0, false
	}
	switch c := p.s[p.i]; {
	case c == '-':
		p.i++
		v, ok := p.parseFactor()
		return -v, ok
	case c == '+':
		p.i++
		return p.parseFactor()
	case c == '(':
		p.i++
		v, ok := p.parseExpr()
		if !ok {
			return 0, false
		}
		p.skipSpace()
		if p.i >= len(p.s) || p.s[p.i] != ')' {
			return 0, false
		}
		p.i++
		return v, true
	case c >= '0' && c <= '9':
		j := p.i
		for j < len(p.s) && p.s[j] >= '0' && p.s[j] <= '9' {
			j++
		}
		n, err := strconv.Atoi(p.s[p.i:j])
		p.i = j
		return n, err == nil
	}
	return 0, false
}

// expandCase handles bash ${NAME^}, ${NAME^^}, ${NAME,},
// ${NAME,,} with an optional pattern.
func (e *paramExpander) expandCase(base paramResult, tail string, known bool, depth int) paramResult {
	upper := tail[0] == '^'
	all := len(tail) > 1 && tail[1] == tail[0]
	patText := tail[1:]
	if all {
		patText = tail[2:]
	}
	pat := "?"
	if patText != "" {
		p := e.expandString(patText, depth+1)
		if p.unknown() || len(p.variants) == 0 {
			if known {
				return paramResult{failClosed: true}
			}
			return paramResult{unknownOther: true}
		}
		// Check every pattern branch by transforming per
		// branch below; keep them all.
		var out []paramVariant
		for _, pv := range p.variants {
			if hasExtglob(pv.text) {
				return paramResult{failClosed: known, unknownOther: !known}
			}
			for _, v := range base.variants {
				out = append(out, paramVariant{
					text: protectVariant(v.text, caseTransform(
						stripQuoteMarkers(v.text), stripQuoteMarkers(pv.text), upper, all)),
					anchored: v.anchored,
				})
			}
		}
		return paramResult{variants: dedupeVariants(out),
			unknownOther: base.unknownOther, unknownPwd: base.unknownPwd,
			failClosed: base.failClosed}
	}
	var out []paramVariant
	for _, v := range base.variants {
		out = append(out, paramVariant{
			text:     protectVariant(v.text, caseTransform(stripQuoteMarkers(v.text), pat, upper, all)),
			anchored: v.anchored,
		})
	}
	return paramResult{variants: dedupeVariants(out),
		unknownOther: base.unknownOther, unknownPwd: base.unknownPwd,
		failClosed: base.failClosed}
}

func caseTransform(value, pat string, upper, all bool) string {
	runes := []rune(value)
	for i, r := range runes {
		if !all && i > 0 {
			break
		}
		if !shellGlobMatch(pat, string(r)) {
			continue
		}
		if upper {
			runes[i] = unicode.ToUpper(r)
		} else {
			runes[i] = unicode.ToLower(r)
		}
	}
	return string(runes)
}

// expandTransform handles bash ${NAME@Q} and friends. The case
// transforms are computed; the quoting/attribute forms are
// checked on the value itself (the safe direction).
func (e *paramExpander) expandTransform(base paramResult, tail string, known bool) paramResult {
	if len(tail) != 2 {
		return paramResult{failClosed: known, unknownOther: !known}
	}
	var out []paramVariant
	for _, v := range base.variants {
		text := stripQuoteMarkers(v.text)
		switch tail[1] {
		case 'U':
			text = strings.ToUpper(text)
		case 'u':
			text = caseTransform(text, "?", true, false)
		case 'L':
			text = strings.ToLower(text)
		case 'Q', 'E', 'P', 'A', 'K', 'k', 'a':
			// Checked as the value itself.
		default:
			return paramResult{failClosed: known, unknownOther: !known}
		}
		out = append(out, paramVariant{
			text: protectVariant(v.text, text), anchored: v.anchored})
	}
	return paramResult{variants: dedupeVariants(out),
		unknownOther: base.unknownOther, unknownPwd: base.unknownPwd,
		failClosed: base.failClosed}
}

// hasShellCwdVar reports whether s references $PWD/$OLDPWD in
// any spelling, exact or operator form (${PWD:-...}, ~+ / ~-
// included).
func hasShellCwdVar(s string) bool {
	if strings.HasPrefix(s, "~+") || strings.HasPrefix(s, "~-") {
		return true
	}
	for _, name := range []string{"PWD", "OLDPWD"} {
		if strings.Contains(s, "${"+name) {
			// ${PWD}, ${PWD:-...}, ${PWD%...}: the character
			// after the name must not extend the name.
			for i := 0; ; {
				j := strings.Index(s[i:], "${"+name)
				if j < 0 {
					break
				}
				after := i + j + 2 + len(name)
				if after >= len(s) || !isVarNameChar(s[after]) {
					return true
				}
				i = after
			}
		}
		for i := 0; i+1+len(name) <= len(s); i++ {
			if s[i] == '$' && s[i+1:i+1+len(name)] == name {
				after := i + 1 + len(name)
				if after == len(s) || !isVarNameChar(s[after]) {
					return true
				}
			}
		}
	}
	return false
}

// recordParamAssigns records ${NAME:=word} / ${NAME=word}
// assignments in tok into vars when NAME is unset or empty, so a
// later $NAME operand is checked against the assigned word
// (`echo ${z:=/tmp/work}; cat $z/l/config.json`). The base may
// also be an element (`${d[i]:=$c}`) or an indirect name
// (`n=u; ${!n:=$c}` assigns through to u, round 19 P2), or a
// nameref (`declare -n r=u; ${r:=$c}` assigns through to u,
// round 20 P3). Arithmetic side effects in a subscript, slice
// offset or $((...)) body are recorded too (`${d[i++]}` updates
// i for later uses, round 20 P2). In a conditional segment the
// assignment may not run, so the word is unioned with the
// previous (possibly unknown) value instead. Nested assignments
// are recorded unioned: an operator word may not expand.
// skipSingleQuotedSpan returns the index just past the
// single-quoted span starting at tok[i] (or len(tok) when
// unterminated). An ANSI-C $'...' span honours backslash
// escapes. Expansions inside single quotes do not run, so
// their side effects must not be recorded: a trap action
// `trap 'f="${!d[++i]}"' DEBUG` used to increment i at
// definition time, so propagation later resolved ++i past
// the code element and the copy was lost (round 21 P3).
func skipSingleQuotedSpan(tok string, i int) int {
	ansiC := i > 0 && tok[i-1] == '$'
	for j := i + 1; j < len(tok); j++ {
		if ansiC && tok[j] == '\\' {
			j++
			continue
		}
		if tok[j] == '\'' {
			return j + 1
		}
	}
	return len(tok)
}

func (s *captureState) recordParamAssigns(tok string, vars map[string][]string, conditional bool) {
	// $((...)) and $[...] bodies at this level; nested
	// braced forms are handled by the recursion below.
	// Single-quoted and escaped expansions do not run.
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
		if tok[i+1] == '{' {
			if _, width, ok := scanBraced(tok[i:]); ok {
				i += width - 1
				continue
			}
			break
		}
		if i+2 < len(tok) && tok[i+1] == '(' && tok[i+2] == '(' {
			width := scanParenGroup(tok[i:])
			if width >= 5 && i+width <= len(tok) {
				recordArithSideEffects(tok[i+3:i+width-2], vars, conditional)
			}
			i += width - 1
		}
		if i+1 < len(tok) && tok[i+1] == '[' {
			if end := strings.IndexByte(tok[i:], ']'); end > 2 {
				recordArithSideEffects(tok[i+2:i+end], vars, conditional)
				i += end
			}
		}
	}
	inDouble = false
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
		if i+1 >= len(tok) || tok[i] != '$' || tok[i+1] != '{' {
			continue
		}
		content, width, ok := scanBraced(tok[i:])
		if !ok {
			return
		}
		applyBracedArithSideEffects(content, vars, conditional)
		if info := bracedBase(content, vars); info.ok && info.assignable {
			for _, op := range []string{":=", "="} {
				if !strings.HasPrefix(info.tail, op) {
					continue
				}
				word := info.tail[len(op):]
				keys, keysExact := info.keys, info.keysExact
				cond := conditional
				namerefTarget := ""
				namerefSubscript := false
				if !info.indirect && !info.wholeArray {
					if target, refCond, isRef, unknown := s.namerefAssignTarget(info.name); isRef {
						if unknown {
							// Assign through an
							// unknown nameref:
							// fail closed, as a
							// plain assignment
							// through it does.
							s.evalOverflow = true
						} else if !info.hasSubscript {
							keys = []string{target}
							keysExact = true
							namerefTarget = target
							cond = cond || refCond
						} else {
							// Assign through a
							// subscripted nameref
							// (`declare -n r=u;
							// e="${r[0]:=$c}"` sets
							// u itself, round 21
							// P3): the subscript
							// applies to the
							// target.
							sub := info.key[len(info.name)+1 : len(info.key)-1]
							namerefTarget = target
							namerefSubscript = true
							cond = cond || refCond
							if strings.Contains(target, "[") {
								base, _ := splitVarName(target)
								keys = dedupeAlts([]string{target, base + "[" + sub + "]"})
								keysExact = false
							} else if _, resolved, exact := resolveElementAlts(target, sub, vars, 0); len(resolved) > 0 {
								keys = resolved
								keysExact = exact
							} else {
								// Unknown index: it
								// may be 0, so the
								// scalar itself may
								// receive the word.
								keys = []string{target, target + "[0]"}
								keysExact = false
							}
						}
					}
				}
				for _, key := range keys {
					alts, exists := rawAlternatives(vars, key)
					if !exists && strings.HasSuffix(key, "[0]") {
						// A scalar's [0] is the scalar
						// itself: `u=hello;
						// e="${u[0]:=$c}"` assigns
						// nothing.
						if base := key[:len(key)-3]; isVarName(base) &&
							len(arrayAllElementKeys(vars, base)) == 0 {
							alts, exists = rawAlternatives(vars, base)
						}
					}
					mayAssign := !exists || !keysExact
					for _, alt := range alts {
						if alt == "" || alt == unknownAlt || alt == overflowAlt {
							mayAssign = true
						}
					}
					if !mayAssign {
						continue
					}
					union := cond || !keysExact ||
						exists && !(len(alts) == 1 && alts[0] == "")
					if union {
						unionVarAlts(vars, key, []string{word})
					} else {
						setVarAlts(vars, key, []string{word})
					}
					if info.hasSubscript && !info.indirect && key != info.name {
						unionVarAlts(vars, info.name, []string{word})
					}
					if namerefTarget != "" {
						if namerefSubscript {
							if base, tail := splitVarName(namerefTarget); strings.HasPrefix(tail, "[") {
								unionVarAlts(vars, base, []string{word})
							} else if key == namerefTarget+"[0]" {
								// [0] of a scalar
								// target is the
								// scalar itself.
								if union {
									unionVarAlts(vars, namerefTarget, []string{word})
								} else {
									setVarAlts(vars, namerefTarget, []string{word})
								}
							} else if !keysExact {
								unionVarAlts(vars, namerefTarget, []string{word})
							}
							// An exact non-zero
							// subscript leaves the
							// scalar itself alone.
						} else if base, tail := splitVarName(namerefTarget); strings.HasPrefix(tail, "[") {
							unionVarAlts(vars, base, []string{word})
						} else if union {
							// A scalar target's [0]
							// is the scalar itself;
							// an array target's [0]
							// is what a nameref
							// assign sets.
							unionVarAlts(vars, namerefTarget+"[0]", []string{word})
						} else {
							setVarAlts(vars, namerefTarget+"[0]", []string{word})
						}
						if cond && !conditional {
							// The declaration may
							// not have run: the
							// name itself may
							// hold the word.
							unionVarAlts(vars, info.name, []string{word})
						}
					}
				}
				break
			}
		}
		// Nested expansions elsewhere in the content,
		// unioned: an operator word may not expand.
		s.recordParamAssigns(content, vars, true)
		i += width - 1
	}
}

// namerefAssignTarget resolves a nameref name to the final
// target key an assign operator through it writes, following
// the chain like assignThroughNameref. unknown reports an
// unknown or cyclic target.
func (s *captureState) namerefAssignTarget(name string) (target string, conditional, isRef, unknown bool) {
	info, ok := s.namerefs[name]
	if !ok {
		return "", false, false, false
	}
	chain := []string{name}
	target, conditional = info.target, info.conditional
	for {
		if target == "" {
			return "", conditional, true, true
		}
		next, isNext := s.namerefs[target]
		if !isNext || strings.Contains(target, "[") {
			return target, conditional, true, false
		}
		for _, seen := range chain {
			if seen == target {
				return "", conditional, true, true
			}
		}
		if len(chain) > 64 {
			return "", conditional, true, true
		}
		chain = append(chain, target)
		conditional = conditional || next.conditional
		target = next.target
	}
}
