// Package logschema is the one source of truth for the shape of Potluck's
// log records in the store: field names, the level vocabulary, roles,
// services and the stream fields (logging standard, log audit part 2). The
// relay, selflog, the agent and obsrec import it so the shapes cannot drift.
package logschema

import "strings"

// Field names every record carries (or carries when known).
const (
	FieldHost      = "host"       // machine name: the machine the record is about, else Potluck's
	FieldNodeID    = "node_id"    // machine id (MAC)
	FieldNodeName  = "node_name"  // copy of host, kept for one retention period after the switch
	FieldService   = "service"    // the program the record is about, normalised
	FieldRole      = "role"       // the machine's role when the record was taken (Role*)
	FieldLevel     = "level"      // one of the Level* names, never empty
	FieldLevelFrom = "level_from" // where the level came from (LevelFrom*)
	FieldSource    = "source"
)

// StreamFields are the store's stream fields for every source: what the
// store groups by. Low-cardinality and stable; level, role, launch_id and
// instance_key change over time and stay plain fields.
const StreamFields = "host,service,source"

// Level is a record's level, by the names the VictoriaLogs UI colours.
type Level string

const (
	LevelDebug     Level = "debug"
	LevelInfo      Level = "info"
	LevelNotice    Level = "notice"
	LevelWarn      Level = "warn"
	LevelError     Level = "error"
	LevelCritical  Level = "critical"
	LevelAlert     Level = "alert"
	LevelEmergency Level = "emergency"
)

// Where a level came from.
const (
	LevelFromPriority = "priority" // the journal's PRIORITY
	LevelFromText     = "text"     // an explicit token at the start of the text
	LevelFromDefault  = "default"  // set by the sender from what the record is
)

// ParseLevel reads a level name, case-insensitive. Besides the Level names
// it takes warning, err, crit, fatal and panic.
func ParseLevel(s string) (Level, bool) {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "debug", "trace":
		return LevelDebug, true
	case "info", "information":
		return LevelInfo, true
	case "notice":
		return LevelNotice, true
	case "warn", "warning":
		return LevelWarn, true
	case "error", "err":
		return LevelError, true
	case "critical", "crit", "fatal":
		return LevelCritical, true
	case "alert":
		return LevelAlert, true
	case "emergency", "emerg", "panic":
		return LevelEmergency, true
	}
	return "", false
}

// Roles of a machine when a record was taken.
const (
	RoleScheduler = "scheduler" // Potluck's own machine, for its own records
	RoleHost      = "host"
	RoleWorker    = "worker"
	RoleIdle      = "idle"
	RoleOff       = "off"
)

// ServicePotluck is the service of Potluck's own records (scheduler lines,
// events, requests, stats).
const ServicePotluck = "potluck"

// Sources of Potluck's structured records (internal/obsrec).
const (
	SourceEvent   = "event"
	SourceRequest = "request"
	SourceStats   = "stats"
)
