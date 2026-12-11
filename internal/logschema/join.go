package logschema

import "strings"

// Multi-line joining (log audit part 2.3). A program that prints a JSON
// document, a stack trace or an indented block has it split into one entry
// per line by the journal (stdout is read line by line) and by the agent's
// launch reader. The sender joins such lines back into one record before
// shipping: it has the order, the process and the timing, the relay has not.
//
// Join decides only from the text; the caller decides which lines may be
// joined at all (the same process, arriving together).

// MaxJoinLines and MaxJoinBytes bound one joined record.
const (
	MaxJoinLines = 500
	MaxJoinBytes = 7 << 10 // under the agent's 8 KiB line limit, with room for the fields
)

// Joiner accumulates the lines of one record.
type Joiner struct {
	lines int
	buf   strings.Builder
	depth int  // open { [ outside strings, over the record so far (JSON records only)
	json  bool // the record began as JSON: its first line opens or is an object or array
	quote bool // inside llama's example_format: '...' block
}

// Len is how many lines the record holds.
func (j *Joiner) Len() int { return j.lines }

// Text is the record so far.
func (j *Joiner) Text() string { return j.buf.String() }

// Reset empties the joiner.
func (j *Joiner) Reset() { *j = Joiner{} }

// Start begins a record with its first line.
func (j *Joiner) Start(line string) {
	j.Reset()
	j.add(line)
}

func (j *Joiner) add(line string) {
	if j.lines > 0 {
		j.buf.WriteByte('\n')
	}
	j.buf.WriteString(line)
	j.lines++
	if j.lines == 1 {
		t := strings.TrimSpace(line)
		j.json = strings.HasPrefix(t, "{") || strings.HasPrefix(t, "[") || strings.HasSuffix(t, "{") || strings.HasSuffix(t, "[")
	}
	if j.json {
		j.depth = max(0, j.depth+braceDelta(line))
	}
	if strings.Contains(line, "example_format: '") {
		j.quote = strings.Count(line[strings.Index(line, "example_format: '")+len("example_format: '"):], "'") == 0
	} else if j.quote && strings.HasSuffix(strings.TrimRight(line, " "), "'") {
		j.quote = false
	}
}

// Join adds line to the record when it continues it, and reports whether it
// did. A line that does not continue the record is left to the caller (who
// ships the record and starts the next one with it).
func (j *Joiner) Join(line string) bool {
	if j.lines == 0 || j.lines >= MaxJoinLines || j.buf.Len()+1+len(line) > MaxJoinBytes {
		return false
	}
	if !Continues(j.Text(), j.depth, j.quote, line) {
		return false
	}
	j.add(line)
	return true
}

// Continues reports whether next continues a record whose text so far is
// prev (with depth open brackets, inside llama's quoted example when quote):
//
//   - an open JSON object or array, or a line that closes one;
//   - a line that starts with white space (an indented block, the frames of
//     a Go or Python trace, llama's sampler block);
//   - the lines of llama's chat-template example.
//
// A line that carries llama's own time and level prefix never continues
// anything: it is a record of its own.
func Continues(prev string, depth int, quote bool, next string) bool {
	if HasLlamaPrefix(next) || next == "" {
		return false
	}
	if quote || depth > 0 {
		return true
	}
	switch next[0] {
	case ' ', '\t', '}', ']', ')':
		return true
	}
	last := prev
	if i := strings.LastIndexByte(prev, '\n'); i >= 0 {
		last = prev[i+1:]
	}
	if strings.HasPrefix(last, "Traceback (most recent call last)") || strings.HasPrefix(last, "goroutine ") && strings.HasSuffix(last, ":") {
		return true
	}
	return false
}

// braceDelta is the change in open brackets of one line, outside JSON strings.
func braceDelta(s string) int {
	d := 0
	in, esc := false, false
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case esc:
			esc = false
		case in && c == '\\':
			esc = true
		case c == '"':
			in = !in
		case in:
		case c == '{' || c == '[':
			d++
		case c == '}' || c == ']':
			d--
		}
	}
	return d
}
