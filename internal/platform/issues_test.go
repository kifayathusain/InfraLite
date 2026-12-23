package platform

import (
	"testing"
	"time"
)

func TestIssueRecurrence(t *testing.T) {
	ctx := t.Context()
	db, err := OpenState(ctx, Config{Mode: "demo", DataDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	for i, active := range []bool{true, true, false, true} {
		if err := ObserveIssue(ctx, db, time.Unix(int64(i), 0), "CPU", "host", "high", active); err != nil {
			t.Fatal(err)
		}
		if i == 0 {
			if _, err := db.Exec("UPDATE issues SET acknowledged=1"); err != nil {
				t.Fatal(err)
			}
		}
		var ack bool
		var first int
		var resolved *int
		if err := db.QueryRow("SELECT acknowledged,first_seen,resolved FROM issues").Scan(&ack, &first, &resolved); err != nil || ack != (i != 3) || (resolved != nil) != (i == 2) || i == 3 && first != 3 {
			t.Fatal(err, i, ack, first, resolved)
		}
	}
}
