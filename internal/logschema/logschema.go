// Package logschema is Potluck's logging standard (log audit 2026-12-10,
// part 2): the field names every record in the log store carries, the level
// words, how a journal entry is named after the program it is about, and the
// store's stream fields. The relay, Potluck's own sender (selflog), the
// observability records (obsrec) and the agent all take them from here, so
// the shapes cannot drift apart.
//
// Every record answers, before anyone reads its text: which machine (host),
// which program (service), how bad (level).
package logschema

import (
	"regexp"
	"strings"
)

// Field names.
const (
	// FieldApp names the application that wrote a record; every record of
	// Potluck has AppPotluck. Other applications writing to the same store
	// set their own.
	FieldApp     = "app"
	FieldTime    = "_time"
	FieldMsg     = "_msg"
	FieldHost    = "host"    // the machine's name: node-1, scheduler-host
	FieldNodeID  = "node_id" // the machine's id (its MAC)
	FieldRole    = "role"    // Role*: the machine's part when the line was taken
	FieldService = "service" // the program the line is about (Service*)
	FieldLevel   = "level"   // Level*
	FieldSource  = "source"  // Source*
	// FieldLevelFrom says where the level came from (LevelFrom*).
	FieldLevelFrom = "level_from"
	// FieldLines is how many physical lines were joined into one record.
	FieldLines = "lines"
	// FieldRepeat and FieldRule mark a record that stands for several lines
	// a rule folded: sum(repeat) over them is the number of lines.
	FieldRepeat = "repeat"
	FieldRule   = "rule"
	// FieldNodeName is the old name of FieldHost. It is still written for one
	// retention period after the switch (14 days), then dropped.
	FieldNodeName = "node_name"
)

// StreamFields is the store's _stream_fields for every record: the UI groups
// by them and shows them in each group header (labels sorted, so the machine
// comes first). They are stable and few; level, role and the launch fields
// change over time and are plain fields.
const StreamFields = "app,host,service"

// AppPotluck is Potluck's FieldApp.
const AppPotluck = "potluck"

// Sources.
const (
	SourceAgent     = "agent"
	SourceLaunch    = "launch"
	SourceChild     = "child" // Potluck's own llama-server output (was "host")
	SourceScheduler = "scheduler"
	SourceEvent     = "event"
	SourceRequest   = "request"
	SourceStats     = "stats"
	SourceClient    = "client"
)

// Roles.
const (
	RoleScheduler = "scheduler"
	RoleHost      = "host"
	RoleWorker    = "worker"
	RoleIdle      = "idle"
	RoleOff       = "off"
)

// Services of Potluck's own programs.
const (
	ServicePotluck = "potluck"
	ServiceAgent   = "potluck-agent"
	ServiceLlama   = "llama-server"
	ServiceRPC     = "rpc-server"
)

// Levels: the words the store's UI colours (vmui: trace debug info notice
// warn error fatal critical alert emergency). Potluck writes these eight.
const (
	LevelDebug     = "debug"
	LevelInfo      = "info"
	LevelNotice    = "notice"
	LevelWarn      = "warn"
	LevelError     = "error"
	LevelCritical  = "critical"
	LevelAlert     = "alert"
	LevelEmergency = "emergency"
)

// Where a level came from.
const (
	LevelFromPriority = "priority" // the journal's PRIORITY, or the sender's own level
	LevelFromText     = "text"     // an explicit level word at the start of the message
	LevelFromDefault  = "default"  // nothing said: info
)

var rank = map[string]int{LevelDebug: 0, LevelInfo: 1, LevelNotice: 2, LevelWarn: 3, LevelError: 4, LevelCritical: 5, LevelAlert: 6, LevelEmergency: 7}

// Rank orders the levels; an unknown word ranks as info.
func Rank(level string) int {
	if r, ok := rank[level]; ok {
		return r
	}
	return rank[LevelInfo]
}

// PriorityLevel is the level of a syslog/journal priority 0..7; ok false out
// of range.
func PriorityLevel(p int) (string, bool) {
	l := []string{LevelEmergency, LevelAlert, LevelCritical, LevelError, LevelWarn, LevelNotice, LevelInfo, LevelDebug}
	if p < 0 || p >= len(l) {
		return "", false
	}
	return l[p], true
}

// Level is a level word (one of the eight). An alias, so the constants stay
// plain strings for the senders that build JSON maps.
type Level = string

// ParseLevel reads a level name, case-insensitive, as NormalizeLevel does;
// ok false for a word it does not know.
func ParseLevel(s string) (Level, bool) {
	l := NormalizeLevel(s)
	return l, l != ""
}

// NormalizeLevel maps the level words programs and older senders use to the
// eight above; "" for a word it does not know.
func NormalizeLevel(s string) string {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "debug", "dbg", "trace", "d", "verbose":
		return LevelDebug
	case "info", "inf", "information", "informational", "i":
		return LevelInfo
	case "notice", "note", "n":
		return LevelNotice
	case "warn", "warning", "wrn", "w":
		return LevelWarn
	case "error", "err", "eror", "e":
		return LevelError
	case "critical", "crit", "fatal", "panic", "f":
		return LevelCritical
	case "alert":
		return LevelAlert
	case "emergency", "emerg":
		return LevelEmergency
	}
	return ""
}

var (
	// llama.cpp: "31.04.693.102 I srv  update_slots: ..." (minutes may grow).
	llamaPrefix = regexp.MustCompile(`^\d+\.\d{2}\.\d{3}\.\d{3} ([DIWEN]) `)
	// Go's log package with a level word: "2026/12/10 10:31:58 WARN ...".
	goLogPrefix = regexp.MustCompile(`^\d{4}/\d{2}/\d{2} \d{2}:\d{2}:\d{2}(?:\.\d+)? ([A-Za-z]+)\b`)
	// slog text: "time=... level=WARN msg=..." (level within the first fields).
	slogLevel = regexp.MustCompile(`^(?:time=\S+ )?level=([A-Za-z]+)\b`)
	// JSON: {"level":"warn"...} or {"severity":"ERROR"...} near the start.
	jsonLevel = regexp.MustCompile(`^\{.{0,200}?"(?:level|severity|lvl)"\s*:\s*"([A-Za-z]+)"`)
	// [WARN] ..., <warn> ...
	bracketLevel = regexp.MustCompile(`^[\[<]([A-Za-z]+)[\]>]\s`)
	// WARNING: ..., Error: ..., FATAL ...
	wordLevel = regexp.MustCompile(`^(DEBUG|INFO|NOTICE|WARN|WARNING|ERROR|FATAL|CRITICAL|PANIC|Warning|Error|Fatal|Panic|warning|error|fatal|panic)(?::|\s)`)
	// glog/klog: "E1210 10:31:58.123456 ..."
	glogPrefix = regexp.MustCompile(`^([IWEF])\d{4} \d{2}:\d{2}:\d{2}\.\d+ `)
)

// LlamaLevel reads the level letter of a llama.cpp log line (llama-server,
// rpc-server with Potluck's fork); ok false when the line has no such prefix
// (a continuation, or a line printed outside the logger).
func LlamaLevel(msg string) (string, bool) {
	m := llamaPrefix.FindStringSubmatch(msg)
	if m == nil {
		return "", false
	}
	if m[1] == "N" { // llama's "none": always printed, plain output
		return LevelInfo, true
	}
	return NormalizeLevel(m[1]), true
}

// HasLlamaPrefix reports whether a line starts with llama.cpp's time and
// level prefix.
func HasLlamaPrefix(msg string) bool { return llamaPrefix.MatchString(msg) }

// TextLevel reads an explicit level word at the start of a message: llama,
// Go log, slog text, JSON, [WORD], WORD:, glog. It never guesses from words
// further in; ok false when there is none.
func TextLevel(msg string) (string, bool) {
	if l, ok := LlamaLevel(msg); ok {
		return l, true
	}
	for _, re := range []*regexp.Regexp{goLogPrefix, slogLevel, jsonLevel, bracketLevel, wordLevel} {
		if m := re.FindStringSubmatch(msg); m != nil {
			if l := NormalizeLevel(m[1]); l != "" {
				return l, true
			}
		}
	}
	if m := glogPrefix.FindStringSubmatch(msg); m != nil {
		return NormalizeLevel(m[1]), true
	}
	return "", false
}

// DecideLevel decides a record's level. given is what the sender said (a journal
// priority already turned into a word, a slog level, or ""); fromPriority6
// is true when given is only the journal's default for a program's stdout
// (priority 6 on _TRANSPORT stdout, or an older agent that cannot say), in
// which case an explicit word at the start of the text wins.
//
// A record joined from several lines takes the highest level any of its
// lines states at its start, when that is higher than what it was given.
func DecideLevel(given string, msg string, textMayOverride bool) (level, from string) {
	g := NormalizeLevel(given)
	if strings.Contains(msg, "\n") {
		if t, ok := linesLevel(msg); ok && (textMayOverride || g == "" || Rank(t) > Rank(g)) {
			return t, LevelFromText
		}
		if g != "" {
			return g, LevelFromPriority
		}
		return LevelInfo, LevelFromDefault
	}
	if g != "" && !textMayOverride {
		return g, LevelFromPriority
	}
	if l, ok := TextLevel(msg); ok {
		return l, LevelFromText
	}
	if g != "" {
		return g, LevelFromPriority
	}
	return LevelInfo, LevelFromDefault
}

// linesLevel is the highest level the lines of a joined record state.
func linesLevel(msg string) (string, bool) {
	best, ok := "", false
	for _, ln := range strings.Split(msg, "\n") {
		if l, found := TextLevel(ln); found && (!ok || Rank(l) > Rank(best)) {
			best, ok = l, true
		}
	}
	return best, ok
}
