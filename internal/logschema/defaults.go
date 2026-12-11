package logschema

import (
	"time"
)

// DefaultRepeatAllow and DefaultRepeatPeriod are the repeat guard: a message
// (numbers ignored) a stream says more than 20 times a minute is folded.
const (
	DefaultRepeatAllow  = 20
	DefaultRepeatPeriod = time.Minute
)

// DefaultRules is Potluck's noise policy for its own records: the output of
// the programs it starts (llama-server, rpc-server) and of its children.
// Rules are tried in order; the first that matches decides. None of them
// catches a line above notice unless it says so (MaxLevel).
func DefaultRules() []Rule {
	llama := []string{SourceLaunch, SourceChild}
	return []Rule{
		// llama-server and rpc-server chatter.
		{Name: "llama-idle", Action: ActionDrop, Sources: llama,
			Match: []string{"update_slots: all slots are idle", " create_check: ", "server_strea: conv_id", " find_better: "}},
		{Name: "llama-progress", Action: ActionSample, Sources: llama, Period: 10 * time.Second,
			Match: []string{"load_progress: fraction=", "[file_load] progress"}},
		{Name: "rpc-conn", Action: ActionCount, Sources: []string{SourceLaunch},
			Match: []string{"Accepted client connection", "peer closed?", "Client connection closed"}},
		{Name: "rpc-banner", Action: ActionDrop, Sources: []string{SourceLaunch}, MaxLevel: LevelWarn, Regex: `^!{10,}$`},
		// An empty line.
		{Name: "empty", Action: ActionDrop, MaxLevel: LevelEmergency, Regex: `^\s*$`},
	}
}

// PolicyRules is the rules in force: the built-in rules less those named in
// off (the setting logs_rules_off).
func PolicyRules(off []string) []Rule {
	var out []Rule
	for _, r := range DefaultRules() {
		if !contains(off, r.Name) {
			out = append(out, r)
		}
	}
	return out
}

// RuleNames is the names of the built-in rules, in order, once each.
func RuleNames() []string {
	var out []string
	for _, r := range DefaultRules() {
		if !contains(out, r.Name) {
			out = append(out, r.Name)
		}
	}
	return append(out, "repeat-guard")
}
