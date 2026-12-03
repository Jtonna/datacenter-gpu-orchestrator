package needstore

import (
	"database/sql"
	"fmt"
	"time"
)

// LastFile is one node's last ready model file: the model file of the last
// load that became ready on the node, the node's kernel boot id when it did,
// and when. Table needs_last_file, ledger needs_lastfile_migrations.
type LastFile struct {
	Node   string
	File   string
	BootID string
	At     time.Time
}

var lastFileMigrations = []func(*sql.Tx) error{
	execMigration(`
CREATE TABLE needs_last_file (
  node     TEXT PRIMARY KEY,
  file     TEXT NOT NULL,
  boot_id  TEXT NOT NULL,
  at       INTEGER NOT NULL
);
`),
}

// PutLastFile stores r, replacing the row of its node. An empty node or file
// returns an error.
func (s *Store) PutLastFile(r LastFile) error {
	if r.Node == "" || r.File == "" {
		return fmt.Errorf("last file: no node or file")
	}
	return s.db.Write(func(tx *sql.Tx) error {
		_, err := tx.Exec(`INSERT INTO needs_last_file (node, file, boot_id, at) VALUES (?,?,?,?)
			ON CONFLICT(node) DO UPDATE SET file = excluded.file, boot_id = excluded.boot_id, at = excluded.at`,
			r.Node, r.File, r.BootID, ms(r.At))
		return err
	})
}

// AllLastFile returns every row, ordered by node, At read back in UTC. No
// rows: nil slice and nil error.
func (s *Store) AllLastFile() ([]LastFile, error) {
	rows, err := s.db.DB().Query(`SELECT node, file, boot_id, at FROM needs_last_file ORDER BY node`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []LastFile
	for rows.Next() {
		var l LastFile
		var at int64
		if err := rows.Scan(&l.Node, &l.File, &l.BootID, &at); err != nil {
			return nil, err
		}
		l.At = fromMS(at)
		out = append(out, l)
	}
	return out, rows.Err()
}
