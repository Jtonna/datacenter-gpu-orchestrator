package logschema

import (
	"strings"
	"time"
)

// DefaultSudoUsers is the user the fleet's own tooling runs sudo as on the
// machines. A sudo command line of any other user is kept at warn.
var DefaultSudoUsers = []string{"admin"}

// NeverDeny are services whose lines carry the keep list's security lines
// (logins, sudo, the kernel, sessions): logs_deny_services never reaches
// the agents for them (they would drop the lines before the keep list), and
// at the relay a deny rule never drops a keep-list line anyway.
var NeverDeny = []string{"ssh", "ssh.*", "sshd", "sshd.*", "sudo", "kernel", "systemd-logind*", "session.scope", "session-*.scope", "user@*", "init.scope"}

// SafeDeny is the part of a deny list agents may drop before sending: the
// entries trimmed, empty ones and NeverDeny ones left out.
func SafeDeny(services []string) []string {
	out := []string{}
	for _, s := range services {
		s = strings.TrimSpace(s)
		if s == "" || anyGlob(NeverDeny, s) || anyGlob(NeverDeny, strings.TrimSuffix(s, ".service")) {
			continue
		}
		out = append(out, s)
	}
	return out
}

// neverFold are lines steady-repeat never folds: a timer's failures and
// state changes, whatever their level.
const neverFold = `(?i)\b(?:unreachable|giving up|fail(?:ed|ure|s)?|refused|time(?:d)? ?out|errors?|panic|denied|abort(?:ed)?|unable|cannot|can't|exited|governor=)`

// DefaultRepeatAllow and DefaultRepeatPeriod are the repeat guard: a message
// (numbers ignored) a stream says more than 20 times a minute is folded.
const (
	DefaultRepeatAllow  = 20
	DefaultRepeatPeriod = time.Minute
)

// userSessionUnits are the units a user manager starts and stops at every
// login on a machine without lingering: their lines say nothing.
var userSessionUnits = []string{
	"pipewire*", "wireplumber*", "filter-chain*", "mpris-proxy*", "dbus.socket", "gpg-agent*", "dirmngr*", "keyboxd*",
	"gnome-keyring*", "gcr-ssh-agent*", "ssh-agent*", "speech-dispatcher*", "pk-debconf-helper*", "snapd.session-agent*",
	"systemd-ask-password*", "launchpadlib-cache-clean*", "app.slice", "session.slice", "background.slice", "paths.target",
	"timers.target", "sockets.target", "basic.target", "default.target", "shutdown.target", "exit.target", "user-*.slice",
	"user-runtime-dir@*", "user@*", "session.scope", "systemd-logind.service", "xdg-*", "obex*", "at-spi*", "spice-vdagent*",
	"systemd-exit.service", "run-user-*.mount",
}

// routineUnits are timers and jobs whose successful runs say nothing.
var routineUnits = []string{
	"fwupd-refresh.service", "motd-news.service", "esm-cache.service", "anacron.service", "apt-daily.service",
	"apt-daily-upgrade.service", "man-db.service", "dpkg-db-backup.service", "systemd-tmpfiles-clean.service",
	"update-notifier-download.service", "update-notifier-motd.service", "e2scrub_all.service", "e2scrub_reap.service",
	"fstrim.service", "cron.service", "logrotate.service", "sysstat-collect.service", "sysstat-summary.service",
	"systemd-timedated.service", "systemd-hostnamed.service", "systemd-localed.service", "fwupd.service", "upower.service",
	"udisks2.service", "packagekit.service", "whoopsie.service", "apport-autoreport.service", "ua-timer.service",
	"apt-news.service", "tmp-*.mount",
}

// DefaultRules is the built-in noise policy (log audit 2026-12-10, part 2.4).
// Rules are tried in order; the first that matches decides. None of them
// catches a line above notice unless it says so (MaxLevel), and the keep
// list (auth failures, refused sudo, sudo of another user, kernel faults) is
// checked before any of them.
func DefaultRules() []Rule {
	j := []string{SourceJournal}
	llama := []string{SourceLaunch, SourceChild}
	ssh := []string{"ssh.service", "sshd.service"}
	return []Rule{
		// Ubuntu Insights and Ubuntu Report: a hardware report printed to the
		// journal one line per entry at every login (no consent, never sent).
		{Name: "insights", Action: ActionDrop, Sources: j, Services: []string{"ubuntu-insights*", "ubuntu-report*"}, MaxLevel: LevelError},
		// The same report from an agent that cannot name the user unit: JSON
		// fragments and the collector's warnings under the user manager.
		{Name: "insights", Action: ActionDrop, Sources: j, Services: []string{"user@*"}, MaxLevel: LevelWarn,
			Regex: `^\s*(?:[{}\[\]],?$|"[A-Za-z]+": )|Consent file not found|failed to read file file=/sys/class/dmi|failed to collect screen info`},
		// sudo command lines: the root audit trail, kept at notice.
		{Name: "sudo-command", Action: ActionKeep, Sources: j, Services: []string{"sudo"}, Match: []string{"COMMAND="}, SetLevel: LevelNotice},
		// Logins that succeeded. root's are kept, each at notice. A key login
		// of a (user, address, key fingerprint) not seen on that machine in
		// 7 days is kept at notice; the same login again is folded into one
		// count record per hour (tooling that logs in every minute). Any
		// other login (a password, keyboard-interactive) is kept, each at
		// notice. Failed logins are on the keep list.
		{Name: "ssh-root-login", Action: ActionKeep, Sources: j, Services: ssh, Regex: `^Accepted \S+ for root from `, SetLevel: LevelNotice},
		{Name: "ssh-login", Action: ActionFirst, Sources: j, Services: ssh, Period: time.Hour, Remember: 7 * 24 * time.Hour, SetLevel: LevelNotice,
			Regex: `^Accepted publickey for (\S+) from (\S+) port [0-9]+ ssh2: \S+ (\S+)`},
		{Name: "ssh-login-other", Action: ActionKeep, Sources: j, Services: ssh, Regex: `^Accepted \S+ for `, SetLevel: LevelNotice},
		// Login and session bookkeeping of ssh, sudo and cron.
		{Name: "session-churn", Action: ActionDrop, Sources: j, Services: []string{"ssh.service", "sudo", "cron.service", "systemd-logind.service", "session.scope", "user@*"},
			Regex: `^pam_unix\((?:sshd|sudo|systemd-user|cron|login|su):session\): session (?:opened|closed)|^New session |^Removed session |^Session \S+ logged out|^Received disconnect from |^Disconnected from user |^Started session-\S+\.scope|^session-\S+\.scope: |^(?:Starting|Stopping|Started|Stopped|Finished) user(?:-runtime-dir)?@|^Created slice user-|^Removed slice user-`},
		{Name: "session-churn", Action: ActionDrop, Sources: j, Services: userSessionUnits},
		// The user bus the user manager starts and stops at every login, and
		// a unit file's warning it prints each time (warn, so named here).
		{Name: "session-churn", Action: ActionDrop, Sources: j, Services: []string{"dbus.service"},
			Regex: `^(?:Starting|Started|Stopping|Stopped) dbus\.service - D-Bus User Message Bus`},
		{Name: "session-churn", Action: ActionDrop, Sources: j, Services: []string{"init.scope"}, Regex: `^user-[0-9]+\.slice: Consumed `},
		{Name: "session-churn", Action: ActionDrop, Sources: j, Services: []string{"user@*"}, MaxLevel: LevelWarn,
			Regex: `^/usr/lib/systemd/user/\S+: Unknown key '[^']*' in section \[\w+\], ignoring\.$`},
		// snapd, socket-started at every login, failing to reach its store.
		{Name: "snapd", Action: ActionCount, Sources: j, Services: []string{"snapd.service", "snapd.socket"}, Period: time.Hour, MaxLevel: LevelWarn},
		// Kernel lines: the GPU thermal limiter as one count a minute (a real
		// signal: sum(repeat) is the number of lines), the dead wifi's scans
		// as one count an hour.
		{Name: "kernel-thermal", Action: ActionCount, Sources: j, Services: []string{ServiceKernel}, MaxLevel: LevelWarn,
			Match: []string{"limiting the clock", "callbacks suppressed"}},
		{Name: "wifi-scan", Action: ActionCount, Sources: j, Services: []string{ServiceKernel}, MaxLevel: LevelError, Period: time.Hour,
			Match: []string{"START SCAN", "SCAN COMPLETED", "woal_cfg80211_scan"}},
		// snapd remounting its squashfs images: the loop device and the
		// AppArmor profiles it reloads unchanged, as one count an hour.
		{Name: "snap-mounts", Action: ActionCount, Sources: j, Services: []string{ServiceKernel}, Period: time.Hour,
			Regex: `^loop[0-9]+: detected capacity change from |apparmor="STATUS" operation="profile_(?:replace|load)" info="same as current profile, skipping"`},
		// Routine timers: their successful runs.
		{Name: "routine-ok", Action: ActionDrop, Sources: j, Services: routineUnits,
			Regex: `^(?:Starting|Started|Finished|Stopping|Stopped) |: Deactivated successfully|: Consumed |^pam_unix\(cron:session\)|^\(root\) CMD \(|^Job .* (?:started|terminated)|^Anacron |^Normal exit|ready for requests|^Using lock path|^Looking for \.upload files|^Updating lvfs$`},
		{Name: "dbus-activation", Action: ActionDrop, Sources: j, Services: []string{"dbus.service"},
			Regex: `^\[system\] (?:Activating via systemd|Successfully activated service)`},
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
		// A timer's steady state: the same journal message (numbers ignored)
		// more than twice an hour, as one count record an hour (a job that
		// runs every minute and finds nothing to do). A change of message, a
		// warning or a failure passes.
		// Never at notice or above, never a line about one launch (their ids
		// differ only in numbers), never a failure or a state change.
		{Name: "steady-repeat", Action: ActionCount, Sources: j, Period: time.Hour, Allow: 2, ByMessage: true, MaxLevel: LevelInfo,
			NotServices: []string{"potluck-launch*", "*N.service", "*N.scope", "*N.mount"}, Unless: neverFold},
	}
}

// DenyRules turns the setting logs_deny_services into rules: every line of
// those services is dropped, whatever its level (the keep list still holds).
func DenyRules(services []string) []Rule {
	var out []Rule
	for _, s := range services {
		if s = strings.TrimSpace(s); s == "" {
			continue
		}
		out = append(out, Rule{Name: "deny:" + s, Action: ActionDrop, Services: []string{s}, MaxLevel: LevelEmergency})
	}
	return out
}

// PolicyRules is the rules in force: the deny rules first, then the
// built-in rules less those named in off (the setting logs_rules_off).
func PolicyRules(deny, off []string) []Rule {
	out := DenyRules(deny)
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
