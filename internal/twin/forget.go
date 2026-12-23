package twin

import (
	"context"
	"database/sql"
	"errors"
)

// ErrContactBusy: a reply to this contact is being written or sent right now.
var ErrContactBusy = errors.New("a reply is in progress")

// DeleteContact forgets a person: every stored message on all their addresses,
// what is waited for or promised, prepared replies and the card itself. A person
// marked "never" keeps the card without any message: without it the next mail
// would create a new one that may be answered. kept reports that case.
func (s *Store) DeleteContact(ctx context.Context, id string) (kept bool, err error) {
	err = s.db.Write(ctx, func(tx *sql.Tx) error {
		var policy string
		if err := tx.QueryRowContext(ctx, "SELECT autonomy_policy FROM contacts WHERE id=?", id).Scan(&policy); errors.Is(err, sql.ErrNoRows) {
			return ErrNotFound
		} else if err != nil {
			return err
		}
		if err := forgetActions(ctx, tx, "(contact_id=? OR json_extract(payload,'$.contact_id')=?)", id, id); err != nil {
			return err
		}
		for _, q := range []string{
			"DELETE FROM contact_messages WHERE EXISTS(SELECT 1 FROM contact_aliases a WHERE a.contact_id=? AND a.channel=contact_messages.channel AND a.address=contact_messages.address)",
			"DELETE FROM commitments WHERE contact_id=?",
			"DELETE FROM autonomy_auto_reservations WHERE contact_id=?",
		} {
			if _, err := tx.ExecContext(ctx, q, id); err != nil {
				return err
			}
		}
		if kept = policy == "never"; kept {
			return audit(ctx, tx, "contact_history_deleted", id)
		}
		if err := dropContact(ctx, tx, id); err != nil {
			return err
		}
		return audit(ctx, tx, "contact_deleted", "")
	})
	return kept, err
}

// DeleteHistory forgets what was collected on a channel, or on all of them when
// channel is empty; account narrows it to one mailbox. People who were only known
// from those messages go as well. A card with a rule of its own, or with an
// address on another channel, stays.
func (s *Store) DeleteHistory(ctx context.Context, channel, account string) error {
	return s.db.Write(ctx, func(tx *sql.Tx) error {
		// The same condition fits contact_messages and commitments.
		const match = "(?='' OR channel=?) AND (?='' OR account=?)"
		args := []any{channel, channel, account, account}

		rows, err := tx.QueryContext(ctx, "SELECT DISTINCT a.contact_id FROM contact_messages m JOIN contact_aliases a ON a.channel=m.channel AND a.address=m.address WHERE (?='' OR m.channel=?) AND (?='' OR m.account=?)", args...)
		if err != nil {
			return err
		}
		var contacts []string
		for rows.Next() {
			var id string
			if err := rows.Scan(&id); err != nil {
				rows.Close()
				return err
			}
			contacts = append(contacts, id)
		}
		err = rows.Err()
		rows.Close()
		if err != nil {
			return err
		}

		if err := forgetActions(ctx, tx, "(?='' OR channel=?) AND (?='' OR json_extract(payload,'$.account')=?)", args...); err != nil {
			return err
		}
		for _, table := range []string{"contact_messages", "commitments"} {
			if _, err := tx.ExecContext(ctx, "DELETE FROM "+table+" WHERE "+match, args...); err != nil {
				return err
			}
		}
		for _, id := range contacts {
			var stay bool
			if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM contacts WHERE id=? AND autonomy_policy!='default')
				OR EXISTS(SELECT 1 FROM contact_aliases WHERE contact_id=? AND ?!='' AND channel!=?)
				OR EXISTS(SELECT 1 FROM contact_messages m JOIN contact_aliases a ON a.channel=m.channel AND a.address=m.address WHERE a.contact_id=?)`, id, id, channel, channel, id).Scan(&stay); err != nil {
				return err
			}
			if stay {
				continue
			}
			if err := dropContact(ctx, tx, id); err != nil {
				return err
			}
		}
		return audit(ctx, tx, "history_deleted", "")
	})
}

func dropContact(ctx context.Context, tx *sql.Tx, id string) error {
	if _, err := tx.ExecContext(ctx, "DELETE FROM contact_aliases WHERE contact_id=?", id); err != nil {
		return err
	}
	_, err := tx.ExecContext(ctx, "DELETE FROM contacts WHERE id=?", id)
	return err
}

// forgetActions deletes the prepared replies that match where, sent ones
// included. SQLite gives the number of a deleted last row to the next one, and
// that number is what "#approve 12" means: the newest row therefore stays as an
// empty shell in state "deleted", which nothing lists.
func forgetActions(ctx context.Context, tx *sql.Tx, where string, args ...any) error {
	var busy bool
	if err := tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM pending_autonomous_actions WHERE state IN ('sending','preparing') AND "+where+")", args...).Scan(&busy); err != nil {
		return err
	}
	if busy {
		return ErrContactBusy
	}
	for _, q := range []string{
		"DELETE FROM autonomy_notifications WHERE action_id IN (SELECT id FROM pending_autonomous_actions WHERE " + where + ")",
		"UPDATE pending_autonomous_actions SET state='deleted',payload='{}',contact_id='',execute_at=NULL WHERE rowid=(SELECT MAX(rowid) FROM pending_autonomous_actions) AND " + where,
		"DELETE FROM pending_autonomous_actions WHERE state!='deleted' AND " + where,
	} {
		if _, err := tx.ExecContext(ctx, q, args...); err != nil {
			return err
		}
	}
	return nil
}
