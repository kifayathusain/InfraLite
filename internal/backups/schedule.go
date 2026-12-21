package backups

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"os"
	"strconv"
	"time"
	_ "time/tzdata"

	"github.com/go-chi/chi/v5"
	"github.com/kifayathusain/InfraLite/internal/platform"
)

type Schedule struct {
	ID            string    `json:"id"`
	InstanceID    string    `json:"instanceId"`
	Database      string    `json:"database"`
	Zone          string    `json:"zone"`
	Hour          int       `json:"hour"`
	Minute        int       `json:"minute"`
	LocalDays     int       `json:"localDays"`
	CloudDays     int       `json:"cloudDays"`
	NextRun       time.Time `json:"nextRun"`
	Enabled       bool      `json:"enabled"`
	DestinationID string    `json:"destinationId,omitempty"`
	Encrypt       bool      `json:"encrypt"`
	actor         string
}

func nextDaily(after time.Time, zone string, hour, minute int) (time.Time, error) {
	loc, err := time.LoadLocation(zone)
	if err != nil || zone == "" || zone == "Local" || hour < 0 || hour > 23 || minute < 0 || minute > 59 {
		return time.Time{}, errors.New("invalid daily schedule")
	}
	// Search wall-clock minutes: skip spring gaps, choose the first fall overlap.
	local := after.In(loc)
	for d := 0; d < 4; d++ {
		day := time.Date(local.Year(), local.Month(), local.Day()+d, 12, 0, 0, 0, loc)
		center := time.Date(day.Year(), day.Month(), day.Day(), hour, minute, 0, 0, loc)
		for t := center.Add(-3 * time.Hour); !t.After(center.Add(3 * time.Hour)); t = t.Add(time.Minute) {
			lt := t.In(loc)
			if lt.Year() == day.Year() && lt.YearDay() == day.YearDay() && lt.Hour() == hour && lt.Minute() == minute {
				if t.After(after) {
					return t.UTC(), nil
				}
				break
			}
		}
	}
	return time.Time{}, errors.New("no next occurrence")
}

const scheduleColumns = "id,instance_id,database_name,zone,hour,minute,local_days,cloud_days,next_run,enabled,actor,destination_id,encrypt"

func scanSchedule(row scanner) (Schedule, error) {
	var a Schedule
	var next int64
	err := row.Scan(&a.ID, &a.InstanceID, &a.Database, &a.Zone, &a.Hour, &a.Minute, &a.LocalDays, &a.CloudDays, &next, &a.Enabled, &a.actor, &a.DestinationID, &a.Encrypt)
	a.NextRun = time.Unix(next, 0).UTC()
	return a, err
}
func (s *Service) schedules(w http.ResponseWriter, r *http.Request) {
	rows, err := s.db.QueryContext(r.Context(), "SELECT "+scheduleColumns+" FROM schedules ORDER BY id LIMIT 200")
	if err != nil {
		problem(w, r, err)
		return
	}
	defer rows.Close()
	items := []Schedule{}
	for rows.Next() {
		a, e := scanSchedule(rows)
		if e != nil {
			problem(w, r, e)
			return
		}
		items = append(items, a)
	}
	if rows.Err() != nil {
		problem(w, r, rows.Err())
		return
	}
	platform.JSON(w, 200, map[string]any{"items": items, "nextCursor": ""})
}
func (s *Service) saveSchedule(w http.ResponseWriter, r *http.Request) {
	var a Schedule
	if !platform.Decode(w, r, &a) {
		return
	}
	next, err := nextDaily(time.Now(), a.Zone, a.Hour, a.Minute)
	if err != nil || !idPattern.MatchString(a.InstanceID) || a.Database == "" || len(a.Database) > 63 || a.LocalDays < 1 || a.LocalDays > 3650 || a.CloudDays < 1 || a.CloudDays > 3650 {
		platform.Problem(w, r, 422, "invalid_schedule", "Choose a daily time, IANA zone and retention days.")
		return
	}
	if a.DestinationID != "" {
		if _, err = s.destination(r.Context(), a.DestinationID); err != nil {
			platform.Problem(w, r, 422, "invalid_destination", "Select a registered destination.")
			return
		}
	}
	a.ID = platform.RandomToken()
	a.NextRun = next
	a.actor = platform.Actor(r.Context())
	s.scheduleMu.Lock()
	defer s.scheduleMu.Unlock()
	_, err = s.db.ExecContext(r.Context(), `INSERT INTO schedules(`+scheduleColumns+`) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?) ON CONFLICT(instance_id,database_name) DO UPDATE SET zone=excluded.zone,hour=excluded.hour,minute=excluded.minute,local_days=excluded.local_days,cloud_days=excluded.cloud_days,next_run=excluded.next_run,enabled=excluded.enabled,destination_id=excluded.destination_id,encrypt=excluded.encrypt`, a.ID, a.InstanceID, a.Database, a.Zone, a.Hour, a.Minute, a.LocalDays, a.CloudDays, next.Unix(), a.Enabled, a.actor, a.DestinationID, a.Encrypt)
	if err != nil {
		problem(w, r, err)
		return
	}
	a, err = scanSchedule(s.db.QueryRowContext(r.Context(), "SELECT "+scheduleColumns+" FROM schedules WHERE instance_id=? AND database_name=?", a.InstanceID, a.Database))
	if err != nil {
		problem(w, r, err)
		return
	}
	platform.JSON(w, 201, a)
}
func (s *Service) Tick(ctx context.Context, now time.Time) error {
	s.scheduleMu.Lock()
	defer s.scheduleMu.Unlock()
	return errors.Join(s.tickBackups(ctx, now), s.tickCleanup(ctx, now))
}

func (s *Service) tickBackups(ctx context.Context, now time.Time) error {
	rows, err := s.db.QueryContext(ctx, "SELECT "+scheduleColumns+" FROM schedules WHERE enabled=1 AND next_run<=? ORDER BY next_run LIMIT 32", now.Unix())
	if err != nil {
		return err
	}
	var due []Schedule
	for rows.Next() {
		a, e := scanSchedule(rows)
		if e != nil {
			rows.Close()
			return e
		}
		due = append(due, a)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return err
	}
	for _, a := range due {
		key := "schedule:" + a.ID + ":" + strconv.FormatInt(a.NextRun.Unix(), 10)
		_, err = s.jobs.Submit(ctx, a.actor, "backup.create", "postgres:"+a.InstanceID, key, "scheduler", Request{InstanceID: a.InstanceID, Database: a.Database, ScheduleID: a.ID, DestinationID: a.DestinationID, Encrypt: a.Encrypt})
		if errors.Is(err, platform.ErrJobConflict) {
			continue
		}
		if err != nil {
			return err
		}
		next, err := nextDaily(now, a.Zone, a.Hour, a.Minute)
		if err != nil {
			return err
		}
		if _, err = s.db.ExecContext(ctx, "UPDATE schedules SET next_run=? WHERE id=? AND next_run=?", next.Unix(), a.ID, a.NextRun.Unix()); err != nil {
			return err
		}
	}
	return nil
}
func (s *Service) RunSchedules(ctx context.Context, report func(error)) {
	ticker := time.NewTicker(30 * time.Second)
	defer ticker.Stop()
	for {
		if err := s.Tick(ctx, time.Now()); err != nil && ctx.Err() == nil {
			report(err)
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

// ScheduleImageCleanup is called at startup after Docker validates the opt-in ID.
func (s *Service) ScheduleImageCleanup(id string) { s.cleanupImage = id }

func (s *Service) tickCleanup(ctx context.Context, now time.Time) error {
	if s.cleanupImage == "" {
		return nil
	}
	target := "images:" + s.cleanupImage
	var done bool
	if err := s.db.QueryRowContext(ctx, "SELECT EXISTS (SELECT 1 FROM jobs WHERE operation='cleanup.scheduled-image' AND target=? AND state='succeeded')", target).Scan(&done); err != nil || done {
		return err
	}
	setting := "cleanup.next." + s.cleanupImage
	next, err := nextDaily(now, "UTC", 3, 0)
	if err != nil {
		return err
	}
	var due int64
	err = s.db.QueryRowContext(ctx, "SELECT value FROM settings WHERE key=?", setting).Scan(&due)
	if errors.Is(err, sql.ErrNoRows) {
		_, err = s.db.ExecContext(ctx, "INSERT INTO settings(key,value) VALUES(?,?)", setting, next.Unix())
		return err
	}
	if err != nil || due > now.Unix() {
		return err
	}
	key := "cleanup:" + s.cleanupImage + ":" + strconv.FormatInt(due, 10)
	_, err = s.jobs.Submit(ctx, platform.Administrator, "cleanup.scheduled-image", target, key, "scheduler", struct{}{})
	if errors.Is(err, platform.ErrJobConflict) {
		return nil
	}
	if err != nil {
		return err
	}
	_, err = s.db.ExecContext(ctx, "UPDATE settings SET value=? WHERE key=? AND value=?", next.Unix(), setting, due)
	return err
}

func (s *Service) retentionCandidates(ctx context.Context, b Backup, days int, filter string, extra ...any) ([]string, error) {
	args := append([]any{b.ScheduleID, b.ID, b.CreatedAt.AddDate(0, 0, -days).Unix()}, extra...)
	rows, err := s.db.QueryContext(ctx, `SELECT id FROM backup_sets
		WHERE schedule_id=? AND id<>? AND created_at<?
		AND NOT EXISTS (SELECT 1 FROM application_backup_sets a WHERE a.backup_id=backup_sets.id)
		AND NOT EXISTS (SELECT 1 FROM backup_uploads u WHERE u.backup_id=backup_sets.id)
		AND NOT EXISTS (SELECT 1 FROM jobs j WHERE j.state IN ('queued','running')
			AND (j.target='backup:'||backup_sets.id OR json_extract(j.payload,'$.backupId')=backup_sets.id))
		AND `+filter+` ORDER BY created_at, id LIMIT 200`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var ids []string
	for rows.Next() {
		var id string
		if err = rows.Scan(&id); err != nil {
			return nil, err
		}
		if idPattern.MatchString(id) {
			ids = append(ids, id)
		}
	}
	return ids, rows.Err()
}

func (s *Service) verifyReplacement(ctx context.Context, b Backup) error {
	f, err := s.verifiedFile(ctx, b)
	if err != nil {
		return errors.New("fresh verified local copy required before expiry")
	}
	return f.Close()
}

func (s *Service) retain(ctx context.Context, b Backup) error {
	if b.ScheduleID == "" {
		return nil
	}
	s.expiryMu.Lock()
	defer s.expiryMu.Unlock()
	var days int
	if err := s.db.QueryRowContext(ctx, "SELECT local_days FROM schedules WHERE id=?", b.ScheduleID).Scan(&days); err != nil {
		return err
	}
	ids, err := s.retentionCandidates(ctx, b, days, "local_expired=0")
	if err != nil || len(ids) == 0 {
		return err
	}
	if err = s.verifyReplacement(ctx, b); err != nil {
		return err
	}
	for _, id := range ids {
		old, err := s.get(ctx, id)
		if err != nil {
			return err
		}
		if old.RemoteDestination != "" && !validGeneration(old.RemoteGeneration) {
			continue
		}
		info, err := os.Lstat(s.path(id))
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		if info != nil && !info.Mode().IsRegular() {
			return errors.New("expired local backup path is not a regular file")
		}
		if err = os.Remove(s.path(id)); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		query := "DELETE FROM backup_sets WHERE id=?"
		if old.RemoteDestination != "" {
			query = "UPDATE backup_sets SET local_expired=1 WHERE id=?"
		}
		if _, err = s.db.ExecContext(ctx, query, id); err != nil {
			return err
		}
	}
	return nil
}
func (s *Service) scheduleRoutes(r chi.Router) {
	r.Get("/schedules", s.schedules)
	r.Post("/schedules", s.saveSchedule)
}

// Expire cloud generations only after a fresh copy to the same destination
// was published and its new local counterpart can still be verified.
func (s *Service) retainCloud(ctx context.Context, b Backup, destination string) error {
	if b.ScheduleID == "" {
		return nil
	}
	s.expiryMu.Lock()
	defer s.expiryMu.Unlock()
	fresh, err := s.get(ctx, b.ID)
	if err != nil || fresh.RemoteDestination != destination || !validGeneration(fresh.RemoteGeneration) {
		return errors.New("fresh verified cloud copy required before expiry")
	}
	var days int
	if err := s.db.QueryRowContext(ctx, "SELECT cloud_days FROM schedules WHERE id=?", b.ScheduleID).Scan(&days); err != nil {
		return err
	}
	ids, err := s.retentionCandidates(ctx, fresh, days, "remote_destination=? AND remote_generation<>''", destination)
	if err != nil || len(ids) == 0 {
		return err
	}
	if err = s.verifyReplacement(ctx, fresh); err != nil {
		return err
	}
	for _, id := range ids {
		old, err := s.get(ctx, id)
		if err != nil {
			return err
		}
		if err = s.deleteCloudObjects(ctx, old); err != nil {
			return err
		}
	}
	return nil
}
