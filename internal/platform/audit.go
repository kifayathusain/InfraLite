package platform

import (
	"context"
	"database/sql"
	"fmt"
	"time"
)

type AuditRecord struct {
	ID        string    `json:"id"`
	Actor     string    `json:"actor"`
	Action    string    `json:"action"`
	Target    string    `json:"target"`
	Outcome   string    `json:"outcome"`
	RequestID string    `json:"requestId"`
	CreatedAt time.Time `json:"createdAt"`
}

type Execer interface {
	ExecContext(context.Context, string, ...any) (sql.Result, error)
}

func Audit(ctx context.Context, db Execer, actor, action, target, outcome, requestID string, at time.Time) error {
	_, err := db.ExecContext(ctx, "INSERT INTO audit_logs(actor,action,target,outcome,request_id,created_at) VALUES (?,?,?,?,?,?)", actor, action, target, outcome, requestID, at.Unix())
	return err
}

func RecentAudit(ctx context.Context, db *sql.DB, before int64, limit int) ([]AuditRecord, error) {
	return SearchAudit(ctx, db, before, limit, "", "")
}
func SearchAudit(ctx context.Context, db *sql.DB, before int64, limit int, action, outcome string) ([]AuditRecord, error) {
	rows, err := db.QueryContext(ctx, "SELECT id,actor,action,target,outcome,request_id,created_at FROM audit_logs WHERE (?=0 OR id<?) AND (?='' OR instr(action,?)>0) AND (?='' OR outcome=?) ORDER BY id DESC LIMIT ?", before, before, action, action, outcome, outcome, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := make([]AuditRecord, 0, limit)
	for rows.Next() {
		var item AuditRecord
		var id, created int64
		if err := rows.Scan(&id, &item.Actor, &item.Action, &item.Target, &item.Outcome, &item.RequestID, &created); err != nil {
			return nil, err
		}
		item.ID = fmt.Sprint(id)
		item.CreatedAt = time.Unix(created, 0).UTC()
		result = append(result, item)
	}
	return result, rows.Err()
}
