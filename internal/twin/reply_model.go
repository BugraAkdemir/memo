package twin

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
)

// RenameProvider follows a provider that got another name: the reply and the
// briefing model keep pointing at it. Unlike a change of preferences it decides
// nothing anew, so scheduled actions go on.
func (s *Store) RenameProvider(ctx context.Context, oldName, newName string) error {
	return s.db.Write(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, "UPDATE twin_reply_model SET provider=? WHERE provider=?", newName, oldName); err != nil {
			return err
		}
		var raw string
		err := tx.QueryRowContext(ctx, "SELECT value FROM twin_preferences WHERE id=1").Scan(&raw)
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		var p Preferences
		if err := json.Unmarshal([]byte(raw), &p); err != nil {
			return err
		}
		if p.Briefing.Model.Provider != oldName {
			return nil
		}
		p.Briefing.Model.Provider = newName
		b, err := json.Marshal(p)
		if err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, "UPDATE twin_preferences SET value=? WHERE id=1", string(b))
		return err
	})
}

// ReplyModel is deliberately independent of decision settings and ordinary
// preferences. Changing channel switches cannot overwrite model selection.
type ReplyModel struct {
	Provider string `json:"provider"`
	Model    string `json:"model"`
}

func (s *Store) ReplyModel(ctx context.Context) (ReplyModel, error) {
	var m ReplyModel
	err := s.db.QueryRowContext(ctx, "SELECT provider,model FROM twin_reply_model WHERE id=1").Scan(&m.Provider, &m.Model)
	if errors.Is(err, sql.ErrNoRows) {
		return m, nil
	}
	return m, err
}
func (s *Store) SaveReplyModel(ctx context.Context, m ReplyModel) error {
	m.Provider = strings.TrimSpace(m.Provider)
	m.Model = strings.TrimSpace(m.Model)
	if (m.Provider == "") != (m.Model == "") || len(m.Provider) > 300 || len(m.Model) > 512 || strings.ContainsAny(m.Provider+m.Model, "\r\n\x00") {
		return ErrInvalid
	}
	return s.db.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, "INSERT INTO twin_reply_model(id,provider,model) VALUES(1,?,?) ON CONFLICT(id) DO UPDATE SET provider=excluded.provider,model=excluded.model", m.Provider, m.Model)
		if err != nil {
			return err
		}
		return audit(ctx, tx, "reply_model_updated", "")
	})
}
