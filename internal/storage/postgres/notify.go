package postgres

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/adnek-com/adnek/internal/notify"
	"github.com/adnek-com/adnek/internal/storage/postgres/pgdb"
)

// notify.Store: notification channels, alerts, scheduled reports and the delivery outbox.

// notifyErr maps no rows and foreign key violations (a site of another org) to notify.ErrNotFound, unique
// violations to notify.ErrExists and check violations to notify.ErrInvalid.
func notifyErr(op string, err error) error {
	var pgErr *pgconn.PgError
	switch {
	case errors.Is(err, pgx.ErrNoRows), errors.As(err, &pgErr) && pgErr.Code == "23503":
		return notify.ErrNotFound
	case errors.As(err, &pgErr) && pgErr.Code == "23505":
		return notify.ErrExists
	case errors.As(err, &pgErr) && pgErr.Code == "23514":
		return fmt.Errorf("%w: %s", notify.ErrInvalid, pgErr.ConstraintName)
	}
	return fmt.Errorf("%s: %w", op, err)
}

func orgOnly(orgID uint32) (int32, error) {
	oid, err := dbID(orgID)
	if err != nil {
		return 0, notify.ErrNotFound
	}
	return oid, nil
}

func ptr8(v pgtype.Int8) *int64 {
	if !v.Valid {
		return nil
	}
	return &v.Int64
}

func int8p(v *int64) pgtype.Int8 {
	if v == nil {
		return pgtype.Int8{}
	}
	return pgtype.Int8{Int64: *v, Valid: true}
}

// channelLang is the stored language of a channel: en unless de (the column's check).
func channelLang(l string) string {
	if l == "de" {
		return l
	}
	return "en"
}

func channel(r pgdb.NotificationChannel) notify.Channel {
	return notify.Channel{ID: r.ID, OrgID: uint32(r.OrgID), Name: r.Name, Kind: r.Kind, Host: r.UrlHost,
		URLSealed: r.UrlSealed, SecretSealed: r.SecretSealed, CreatedBy: r.CreatedByUserID.Int64,
		CreatedAt: r.CreatedAt, UpdatedAt: r.UpdatedAt, Language: r.Language, VerifiedAt: r.VerifiedAt}
}

// ListChannels returns the org's channels by name.
func (db *DB) ListChannels(ctx context.Context, orgID uint32) ([]notify.Channel, error) {
	oid, err := orgOnly(orgID)
	if err != nil {
		return nil, err
	}
	rows, err := db.q.ListChannels(ctx, oid)
	if err != nil {
		return nil, fmt.Errorf("list channels: %w", err)
	}
	out := make([]notify.Channel, len(rows))
	for i, r := range rows {
		out[i] = channel(r)
	}
	return out, nil
}

// GetChannel returns a channel of the org, or notify.ErrNotFound.
func (db *DB) GetChannel(ctx context.Context, orgID uint32, id int64) (notify.Channel, error) {
	oid, err := orgOnly(orgID)
	if err != nil {
		return notify.Channel{}, err
	}
	r, err := db.q.GetChannel(ctx, pgdb.GetChannelParams{OrgID: oid, ID: id})
	if err != nil {
		return notify.Channel{}, notifyErr("get channel", err)
	}
	return channel(r), nil
}

// CreateChannel stores a sealed channel.
func (db *DB) CreateChannel(ctx context.Context, c notify.Channel) (notify.Channel, error) {
	oid, err := orgOnly(c.OrgID)
	if err != nil {
		return notify.Channel{}, err
	}
	r, err := db.q.CreateChannel(ctx, pgdb.CreateChannelParams{OrgID: oid, Name: c.Name, Kind: c.Kind, UrlHost: c.Host,
		UrlSealed: c.URLSealed, SecretSealed: c.SecretSealed, CreatedByUserID: id8(c.CreatedBy), Language: channelLang(c.Language)})
	if err != nil {
		return notify.Channel{}, notifyErr("create channel", err)
	}
	return channel(r), nil
}

// UpdateChannel replaces name, URL and secret of channel c.ID in c.OrgID.
func (db *DB) UpdateChannel(ctx context.Context, c notify.Channel) (notify.Channel, error) {
	oid, err := orgOnly(c.OrgID)
	if err != nil {
		return notify.Channel{}, err
	}
	r, err := db.q.UpdateChannel(ctx, pgdb.UpdateChannelParams{OrgID: oid, ID: c.ID, Name: c.Name, UrlHost: c.Host,
		UrlSealed: c.URLSealed, SecretSealed: c.SecretSealed, Language: channelLang(c.Language), VerifiedAt: c.VerifiedAt})
	if err != nil {
		return notify.Channel{}, notifyErr("update channel", err)
	}
	return channel(r), nil
}

// VerifyChannel marks channel id of the org verified at at if its sealed URL is still urlSealed (the one a person
// tested); false when it changed or the channel is gone. Nothing else of the row is written.
func (db *DB) VerifyChannel(ctx context.Context, orgID uint32, id int64, urlSealed []byte, at time.Time) (bool, error) {
	oid, err := orgOnly(orgID)
	if err != nil {
		return false, err
	}
	n, err := db.q.VerifyChannel(ctx, pgdb.VerifyChannelParams{OrgID: oid, ID: id, UrlSealed: urlSealed, VerifiedAt: &at})
	if err != nil {
		return false, fmt.Errorf("verify channel: %w", err)
	}
	return n == 1, nil
}

// DeleteChannel deletes a channel of the org (alerts keep its id and log a failed delivery).
func (db *DB) DeleteChannel(ctx context.Context, orgID uint32, id int64) error {
	oid, err := orgOnly(orgID)
	if err != nil {
		return err
	}
	n, err := db.q.DeleteChannel(ctx, pgdb.DeleteChannelParams{OrgID: oid, ID: id})
	if err != nil {
		return fmt.Errorf("delete channel: %w", err)
	}
	if n == 0 {
		return notify.ErrNotFound
	}
	return nil
}

// ChannelUsage counts the org's alerts per channel id.
func (db *DB) ChannelUsage(ctx context.Context, orgID uint32) (map[int64]int, error) {
	oid, err := orgOnly(orgID)
	if err != nil {
		return nil, err
	}
	rows, err := db.q.ChannelUsage(ctx, oid)
	if err != nil {
		return nil, fmt.Errorf("channel usage: %w", err)
	}
	out := make(map[int64]int, len(rows))
	for _, r := range rows {
		out[r.ChannelID] = int(r.Alerts)
	}
	return out, nil
}

func alert(r pgdb.Alert) notify.Alert {
	a := notify.Alert{ID: r.ID, OrgID: uint32(r.OrgID), SiteID: uint32(r.SiteID), Name: r.Name,
		AlertRule: notify.AlertRule{Metric: r.Metric, Filter: r.Filter, Period: r.Period, Condition: r.Condition, Threshold: r.Threshold,
			BaselineWeeks: int(r.BaselineWeeks), MinChange: r.MinChange},
		Enabled: r.Enabled, State: r.LastState, LastPeriod: r.LastPeriod, LastFiredAt: r.LastFiredAt,
		CreatedBy: r.CreatedByUserID.Int64, CreatedAt: r.CreatedAt, UpdatedAt: r.UpdatedAt}
	if r.LastValue.Valid {
		a.LastValue = &r.LastValue.Float64
	}
	_ = json.Unmarshal(r.Channels, &a.Channels)
	if a.Channels.MemberIDs == nil {
		a.Channels.MemberIDs = []int64{}
	}
	if a.Channels.ChannelIDs == nil {
		a.Channels.ChannelIDs = []int64{}
	}
	return a
}

func alerts(rows []pgdb.Alert) []notify.Alert {
	out := make([]notify.Alert, len(rows))
	for i, r := range rows {
		out[i] = alert(r)
	}
	return out
}

// ListAlerts returns the alerts of a site.
func (db *DB) ListAlerts(ctx context.Context, orgID, siteID uint32) ([]notify.Alert, error) {
	oid, sid, err := ids(orgID, siteID)
	if err != nil {
		return nil, notify.ErrNotFound
	}
	rows, err := db.q.ListAlerts(ctx, pgdb.ListAlertsParams{OrgID: oid, SiteID: sid})
	if err != nil {
		return nil, fmt.Errorf("list alerts: %w", err)
	}
	return alerts(rows), nil
}

// GetAlert returns an alert of the org, or notify.ErrNotFound.
func (db *DB) GetAlert(ctx context.Context, orgID uint32, id int64) (notify.Alert, error) {
	oid, err := orgOnly(orgID)
	if err != nil {
		return notify.Alert{}, err
	}
	r, err := db.q.GetAlert(ctx, pgdb.GetAlertParams{OrgID: oid, ID: id})
	if err != nil {
		return notify.Alert{}, notifyErr("get alert", err)
	}
	return alert(r), nil
}

// CreateAlert stores a new alert; a site of another org is notify.ErrNotFound.
func (db *DB) CreateAlert(ctx context.Context, a notify.Alert) (notify.Alert, error) {
	oid, sid, err := ids(a.OrgID, a.SiteID)
	if err != nil {
		return notify.Alert{}, notify.ErrNotFound
	}
	ch, _ := json.Marshal(a.Channels)
	r, err := db.q.CreateAlert(ctx, pgdb.CreateAlertParams{OrgID: oid, SiteID: sid, Name: a.Name, Metric: a.Metric,
		Filter: a.Filter, Period: a.Period, Condition: a.Condition, Threshold: a.Threshold, BaselineWeeks: int16(a.BaselineWeeks), //nolint:gosec // 0 or 4-8 (ValidateRule)
		MinChange: a.MinChange, Channels: ch, Enabled: a.Enabled,
		CreatedByUserID: id8(a.CreatedBy)})
	if err != nil {
		return notify.Alert{}, notifyErr("create alert", err)
	}
	return alert(r), nil
}

// UpdateAlert replaces the rule, targets, switch and state fields of alert a.ID in a.OrgID.
func (db *DB) UpdateAlert(ctx context.Context, a notify.Alert) (notify.Alert, error) {
	oid, err := orgOnly(a.OrgID)
	if err != nil {
		return notify.Alert{}, err
	}
	ch, _ := json.Marshal(a.Channels)
	p := pgdb.UpdateAlertParams{OrgID: oid, ID: a.ID, Name: a.Name, Metric: a.Metric, Filter: a.Filter, Period: a.Period,
		Condition: a.Condition, Threshold: a.Threshold, BaselineWeeks: int16(a.BaselineWeeks), MinChange: a.MinChange, //nolint:gosec // 0 or 4-8 (ValidateRule)
		Channels: ch, Enabled: a.Enabled, LastState: a.State, LastPeriod: a.LastPeriod}
	if a.LastValue != nil {
		p.LastValue = pgtype.Float8{Float64: *a.LastValue, Valid: true}
	}
	r, err := db.q.UpdateAlert(ctx, p)
	if err != nil {
		return notify.Alert{}, notifyErr("update alert", err)
	}
	return alert(r), nil
}

// DeleteAlert deletes an alert of the org (and its delivery log).
func (db *DB) DeleteAlert(ctx context.Context, orgID uint32, id int64) error {
	oid, err := orgOnly(orgID)
	if err != nil {
		return err
	}
	n, err := db.q.DeleteAlert(ctx, pgdb.DeleteAlertParams{OrgID: oid, ID: id})
	if err != nil {
		return fmt.Errorf("delete alert: %w", err)
	}
	if n == 0 {
		return notify.ErrNotFound
	}
	return nil
}

// EnabledAlerts returns every enabled alert of every org (the notifications job).
func (db *DB) EnabledAlerts(ctx context.Context) ([]notify.Alert, error) {
	rows, err := db.q.EnabledAlerts(ctx)
	if err != nil {
		return nil, fmt.Errorf("enabled alerts: %w", err)
	}
	return alerts(rows), nil
}

// RecordAlert stores an evaluation and its deliveries in one transaction.
func (db *DB) RecordAlert(ctx context.Context, e notify.AlertEvaluation, ds []notify.Delivery) error {
	oid, err := orgOnly(e.OrgID)
	if err != nil {
		return err
	}
	return pgx.BeginFunc(ctx, db.Pool, func(tx pgx.Tx) error {
		q := db.q.WithTx(tx)
		p := pgdb.RecordAlertParams{OrgID: oid, ID: e.ID, LastState: e.State, LastPeriod: &e.Period, LastFiredAt: e.LastFiredAt}
		if e.Value != nil {
			p.LastValue = pgtype.Float8{Float64: *e.Value, Valid: true}
		}
		n, err := q.RecordAlert(ctx, p)
		if err != nil {
			return fmt.Errorf("record alert: %w", err)
		}
		if n == 0 {
			return notify.ErrNotFound // deleted meanwhile: no deliveries
		}
		return insertDeliveries(ctx, q, ds)
	})
}

func report(r pgdb.ScheduledReport) notify.Report {
	out := notify.Report{ID: r.ID, OrgID: uint32(r.OrgID), ReportFields: notify.ReportFields{
		Name: r.Name, Period: r.Period, SendHour: int(r.SendHour), Timezone: r.Timezone, CSV: r.Csv, PDF: r.Pdf,
		MemberIDs: r.MemberIds, Enabled: r.Enabled,
	}, LastPeriod: r.LastPeriod, LastSentAt: r.LastSentAt, CreatedBy: r.CreatedByUserID.Int64,
		CreatedAt: r.CreatedAt, UpdatedAt: r.UpdatedAt}
	out.SiteIDs = make([]uint32, len(r.SiteIds))
	for i, id := range r.SiteIds {
		out.SiteIDs[i] = uint32(id)
	}
	_ = json.Unmarshal(r.Sections, &out.Sections)
	return out
}

func reports(rows []pgdb.ScheduledReport) []notify.Report {
	out := make([]notify.Report, len(rows))
	for i, r := range rows {
		out[i] = report(r)
	}
	return out
}

func reportSiteIDs(in []uint32) ([]int32, error) {
	out := make([]int32, len(in))
	for i, id := range in {
		v, err := dbID(id)
		if err != nil {
			return nil, notify.ErrNotFound
		}
		out[i] = v
	}
	return out, nil
}

// ListReports returns the org's scheduled reports.
func (db *DB) ListReports(ctx context.Context, orgID uint32) ([]notify.Report, error) {
	oid, err := orgOnly(orgID)
	if err != nil {
		return nil, err
	}
	rows, err := db.q.ListReports(ctx, oid)
	if err != nil {
		return nil, fmt.Errorf("list reports: %w", err)
	}
	return reports(rows), nil
}

// GetReport returns a report of the org, or notify.ErrNotFound.
func (db *DB) GetReport(ctx context.Context, orgID uint32, id int64) (notify.Report, error) {
	oid, err := orgOnly(orgID)
	if err != nil {
		return notify.Report{}, err
	}
	r, err := db.q.GetReport(ctx, pgdb.GetReportParams{OrgID: oid, ID: id})
	if err != nil {
		return notify.Report{}, notifyErr("get report", err)
	}
	return report(r), nil
}

// CreateReport stores a new report (the caller checked that its sites belong to the org).
func (db *DB) CreateReport(ctx context.Context, r notify.Report) (notify.Report, error) {
	oid, err := orgOnly(r.OrgID)
	if err != nil {
		return notify.Report{}, err
	}
	sids, err := reportSiteIDs(r.SiteIDs)
	if err != nil {
		return notify.Report{}, err
	}
	sec, _ := json.Marshal(r.Sections)
	row, err := db.q.CreateReport(ctx, pgdb.CreateReportParams{OrgID: oid, Name: r.Name, SiteIds: sids, Sections: sec,
		Period: r.Period, SendHour: int16(r.SendHour), Timezone: r.Timezone, Csv: r.CSV, MemberIds: r.MemberIDs,
		Enabled: r.Enabled, LastPeriod: r.LastPeriod, CreatedByUserID: id8(r.CreatedBy), Pdf: r.PDF})
	if err != nil {
		return notify.Report{}, notifyErr("create report", err)
	}
	return report(row), nil
}

// UpdateReport replaces the fields and last_period of report r.ID in r.OrgID.
func (db *DB) UpdateReport(ctx context.Context, r notify.Report) (notify.Report, error) {
	oid, err := orgOnly(r.OrgID)
	if err != nil {
		return notify.Report{}, err
	}
	sids, err := reportSiteIDs(r.SiteIDs)
	if err != nil {
		return notify.Report{}, err
	}
	sec, _ := json.Marshal(r.Sections)
	row, err := db.q.UpdateReport(ctx, pgdb.UpdateReportParams{OrgID: oid, ID: r.ID, Name: r.Name, SiteIds: sids,
		Sections: sec, Period: r.Period, SendHour: int16(r.SendHour), Timezone: r.Timezone, Csv: r.CSV,
		MemberIds: r.MemberIDs, Enabled: r.Enabled, LastPeriod: r.LastPeriod, Pdf: r.PDF})
	if err != nil {
		return notify.Report{}, notifyErr("update report", err)
	}
	return report(row), nil
}

// DeleteReport deletes a report of the org (and its delivery log).
func (db *DB) DeleteReport(ctx context.Context, orgID uint32, id int64) error {
	oid, err := orgOnly(orgID)
	if err != nil {
		return err
	}
	n, err := db.q.DeleteReport(ctx, pgdb.DeleteReportParams{OrgID: oid, ID: id})
	if err != nil {
		return fmt.Errorf("delete report: %w", err)
	}
	if n == 0 {
		return notify.ErrNotFound
	}
	return nil
}

// EnabledReports returns every enabled report of every org (the notifications job).
func (db *DB) EnabledReports(ctx context.Context) ([]notify.Report, error) {
	rows, err := db.q.EnabledReports(ctx)
	if err != nil {
		return nil, fmt.Errorf("enabled reports: %w", err)
	}
	return reports(rows), nil
}

// RecordReport marks period as sent and stores the deliveries in one transaction.
func (db *DB) RecordReport(ctx context.Context, orgID uint32, id int64, period, at time.Time, ds []notify.Delivery) error {
	oid, err := orgOnly(orgID)
	if err != nil {
		return err
	}
	return pgx.BeginFunc(ctx, db.Pool, func(tx pgx.Tx) error {
		q := db.q.WithTx(tx)
		n, err := q.RecordReport(ctx, pgdb.RecordReportParams{OrgID: oid, ID: id, LastPeriod: &period, LastSentAt: &at})
		if err != nil {
			return fmt.Errorf("record report: %w", err)
		}
		if n == 0 {
			return notify.ErrNotFound
		}
		return insertDeliveries(ctx, q, ds)
	})
}

func insertDeliveries(ctx context.Context, q *pgdb.Queries, ds []notify.Delivery) error {
	for _, d := range ds {
		oid, err := orgOnly(d.OrgID)
		if err != nil {
			return err
		}
		if err := q.InsertDelivery(ctx, pgdb.InsertDeliveryParams{OrgID: oid, AlertID: int8p(d.AlertID),
			ReportID: int8p(d.ReportID), ChannelID: int8p(d.ChannelID), Event: d.Event, Kind: d.Kind, Target: d.Target,
			Status: d.Status, Attempts: int16(min(d.Attempts, 100)), NextAttemptAt: d.NextAttemptAt, Error: d.Error,
			Payload: d.Payload, SentAt: d.SentAt, WebhookID: int8p(d.WebhookID),
			IdempotencyKey: pgtype.Text{String: d.IdempotencyKey, Valid: d.IdempotencyKey != ""}}); err != nil {
			return notifyErr("insert delivery", err)
		}
	}
	return nil
}

// InsertDeliveries stores deliveries in one transaction.
func (db *DB) InsertDeliveries(ctx context.Context, ds []notify.Delivery) error {
	if len(ds) == 0 {
		return nil
	}
	return pgx.BeginFunc(ctx, db.Pool, func(tx pgx.Tx) error { return insertDeliveries(ctx, db.q.WithTx(tx), ds) })
}

// PendingDeliveries returns due outbox rows, oldest first, without their payload (DeliveryPayload).
func (db *DB) PendingDeliveries(ctx context.Context, now time.Time, limit int) ([]notify.Delivery, error) {
	rows, err := db.q.PendingDeliveries(ctx, pgdb.PendingDeliveriesParams{NextAttemptAt: &now, Limit: int32(min(limit, 10000))})
	if err != nil {
		return nil, fmt.Errorf("pending deliveries: %w", err)
	}
	out := make([]notify.Delivery, len(rows))
	for i, r := range rows {
		out[i] = notify.Delivery{ID: r.ID, OrgID: uint32(r.OrgID), AlertID: ptr8(r.AlertID), ReportID: ptr8(r.ReportID),
			ChannelID: ptr8(r.ChannelID), Event: r.Event, Kind: r.Kind, Target: r.Target, Status: r.Status,
			Attempts: int(r.Attempts), NextAttemptAt: r.NextAttemptAt, Error: r.Error,
			CreatedAt: r.CreatedAt, SentAt: r.SentAt, WebhookID: ptr8(r.WebhookID), IdempotencyKey: r.IdempotencyKey.String}
	}
	return out, nil
}

// DeliveryPayload returns the payload of an outbox row (notify.ErrNotFound: no such row).
func (db *DB) DeliveryPayload(ctx context.Context, orgID uint32, id int64) ([]byte, error) {
	oid, err := orgOnly(orgID)
	if err != nil {
		return nil, err
	}
	p, err := db.q.DeliveryPayload(ctx, pgdb.DeliveryPayloadParams{OrgID: oid, ID: id})
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, notify.ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("delivery payload: %w", err)
	}
	return p, nil
}

// FinishDelivery records an attempt; final rows drop their payload.
func (db *DB) FinishDelivery(ctx context.Context, d notify.Delivery) error {
	oid, err := orgOnly(d.OrgID)
	if err != nil {
		return err
	}
	err = db.q.FinishDelivery(ctx, pgdb.FinishDeliveryParams{OrgID: oid, ID: d.ID, Status: d.Status,
		Attempts: int16(min(d.Attempts, 100)), NextAttemptAt: d.NextAttemptAt, Error: d.Error, SentAt: d.SentAt})
	if err != nil {
		return fmt.Errorf("finish delivery: %w", err)
	}
	return nil
}

// ListDeliveries returns the newest delivery log rows of an org, optionally of one alert or report.
func (db *DB) ListDeliveries(ctx context.Context, f notify.DeliveryFilter) ([]notify.Delivery, error) {
	oid, err := orgOnly(f.OrgID)
	if err != nil {
		return nil, err
	}
	rows, err := db.q.ListDeliveries(ctx, pgdb.ListDeliveriesParams{OrgID: oid, AlertID: f.AlertID, ReportID: f.ReportID,
		WebhookID: f.WebhookID, Lim: int32(min(max(f.Limit, 1), 500))})
	if err != nil {
		return nil, fmt.Errorf("list deliveries: %w", err)
	}
	out := make([]notify.Delivery, len(rows))
	for i, r := range rows {
		out[i] = notify.Delivery{ID: r.ID, OrgID: uint32(r.OrgID), AlertID: ptr8(r.AlertID), ReportID: ptr8(r.ReportID),
			ChannelID: ptr8(r.ChannelID), Event: r.Event, Kind: r.Kind, Target: r.Target, Status: r.Status,
			Attempts: int(r.Attempts), NextAttemptAt: r.NextAttemptAt, Error: r.Error, CreatedAt: r.CreatedAt, SentAt: r.SentAt,
			WebhookID: ptr8(r.WebhookID)}
	}
	return out, nil
}

// PruneDeliveries deletes final log rows created before before.
func (db *DB) PruneDeliveries(ctx context.Context, before time.Time) (int64, error) {
	n, err := db.q.PruneDeliveries(ctx, before)
	if err != nil {
		return 0, fmt.Errorf("prune deliveries: %w", err)
	}
	return n, nil
}

var _ notify.Store = (*DB)(nil)

func eventWebhook(r pgdb.EventWebhook) notify.EventWebhook {
	return notify.EventWebhook{ID: r.ID, OrgID: uint32(r.OrgID), SiteID: uint32(r.SiteID), ChannelID: r.ChannelID,
		Events: r.Events, GoalIDs: r.GoalIds, Enabled: r.Enabled, CreatedBy: r.CreatedByUserID.Int64,
		CreatedAt: r.CreatedAt, UpdatedAt: r.UpdatedAt}
}

func webhookIDs(w notify.EventWebhook) (oid, sid int32, goals []int64, err error) {
	if oid, err = orgOnly(w.OrgID); err != nil {
		return
	}
	if sid, err = dbID(w.SiteID); err != nil {
		return 0, 0, nil, notify.ErrNotFound
	}
	goals = w.GoalIDs
	if goals == nil {
		goals = []int64{}
	}
	return
}

// ListEventWebhooks returns the event webhooks of a site.
func (db *DB) ListEventWebhooks(ctx context.Context, orgID, siteID uint32) ([]notify.EventWebhook, error) {
	oid, sid, _, err := webhookIDs(notify.EventWebhook{OrgID: orgID, SiteID: siteID})
	if err != nil {
		return nil, err
	}
	rows, err := db.q.ListEventWebhooks(ctx, pgdb.ListEventWebhooksParams{OrgID: oid, SiteID: sid})
	if err != nil {
		return nil, fmt.Errorf("list event webhooks: %w", err)
	}
	out := make([]notify.EventWebhook, len(rows))
	for i, r := range rows {
		out[i] = eventWebhook(r)
	}
	return out, nil
}

// GetEventWebhook returns an event webhook of the org, or notify.ErrNotFound.
func (db *DB) GetEventWebhook(ctx context.Context, orgID uint32, id int64) (notify.EventWebhook, error) {
	oid, err := orgOnly(orgID)
	if err != nil {
		return notify.EventWebhook{}, err
	}
	r, err := db.q.GetEventWebhook(ctx, pgdb.GetEventWebhookParams{OrgID: oid, ID: id})
	if err != nil {
		return notify.EventWebhook{}, notifyErr("get event webhook", err)
	}
	return eventWebhook(r), nil
}

// CreateEventWebhook stores a webhook (the caller checked that the channel belongs to the org); a second webhook
// of the same site and channel is notify.ErrExists.
func (db *DB) CreateEventWebhook(ctx context.Context, w notify.EventWebhook) (notify.EventWebhook, error) {
	oid, sid, goals, err := webhookIDs(w)
	if err != nil {
		return notify.EventWebhook{}, err
	}
	r, err := db.q.CreateEventWebhook(ctx, pgdb.CreateEventWebhookParams{OrgID: oid, SiteID: sid, ChannelID: w.ChannelID,
		Events: w.Events, GoalIds: goals, Enabled: w.Enabled, CreatedByUserID: id8(w.CreatedBy)})
	if err != nil {
		return notify.EventWebhook{}, notifyErr("create event webhook", err)
	}
	return eventWebhook(r), nil
}

// UpdateEventWebhook replaces channel, events, goals and enabled of webhook w.ID in w.OrgID.
func (db *DB) UpdateEventWebhook(ctx context.Context, w notify.EventWebhook) (notify.EventWebhook, error) {
	oid, _, goals, err := webhookIDs(w)
	if err != nil {
		return notify.EventWebhook{}, err
	}
	r, err := db.q.UpdateEventWebhook(ctx, pgdb.UpdateEventWebhookParams{OrgID: oid, ID: w.ID, ChannelID: w.ChannelID,
		Events: w.Events, GoalIds: goals, Enabled: w.Enabled})
	if err != nil {
		return notify.EventWebhook{}, notifyErr("update event webhook", err)
	}
	return eventWebhook(r), nil
}

// DeleteEventWebhook deletes a webhook of the org (and its delivery log).
func (db *DB) DeleteEventWebhook(ctx context.Context, orgID uint32, id int64) error {
	oid, err := orgOnly(orgID)
	if err != nil {
		return err
	}
	n, err := db.q.DeleteEventWebhook(ctx, pgdb.DeleteEventWebhookParams{OrgID: oid, ID: id})
	if err != nil {
		return fmt.Errorf("delete event webhook: %w", err)
	}
	if n == 0 {
		return notify.ErrNotFound
	}
	return nil
}

// ActiveEventWebhooks returns every enabled event webhook with its channel's kind and name (the ingest workers).
func (db *DB) ActiveEventWebhooks(ctx context.Context) ([]notify.EventWebhook, error) {
	rows, err := db.q.ActiveEventWebhooks(ctx)
	if err != nil {
		return nil, fmt.Errorf("active event webhooks: %w", err)
	}
	out := make([]notify.EventWebhook, len(rows))
	for i, r := range rows {
		out[i] = eventWebhook(pgdb.EventWebhook{ID: r.ID, OrgID: r.OrgID, SiteID: r.SiteID, ChannelID: r.ChannelID,
			Events: r.Events, GoalIds: r.GoalIds, Enabled: r.Enabled, CreatedByUserID: r.CreatedByUserID,
			CreatedAt: r.CreatedAt, UpdatedAt: r.UpdatedAt})
		out[i].ChannelKind, out[i].ChannelName, out[i].ChannelLang = r.ChannelKind, r.ChannelName, r.ChannelLanguage
	}
	return out, nil
}

// InsertEventDeliveries stores event webhook deliveries in one transaction; rows whose (webhook, idempotency
// key) exists are skipped (a redelivered ingest batch).
func (db *DB) InsertEventDeliveries(ctx context.Context, ds []notify.Delivery) error {
	return db.InsertDeliveries(ctx, ds)
}

// EventDeliveryCounts counts the deliveries of each webhook created within the last hour (the ingest workers'
// cross-org cap check), drop markers excluded.
func (db *DB) EventDeliveryCounts(ctx context.Context, webhookIDs []int64) (map[int64]int, error) {
	rows, err := db.q.EventDeliveryCounts(ctx, webhookIDs)
	if err != nil {
		return nil, fmt.Errorf("event delivery counts: %w", err)
	}
	out := make(map[int64]int, len(rows))
	for _, r := range rows {
		out[r.WebhookID] = int(r.N)
	}
	return out, nil
}

// QueuedEventKeys returns the pairs of webhookIDs and keys that are already stored in org's delivery log.
func (db *DB) QueuedEventKeys(ctx context.Context, orgID uint32, webhookIDs []int64, keys []string) (map[notify.EventKey]bool, error) {
	oid, err := orgOnly(orgID)
	if err != nil {
		return nil, err
	}
	rows, err := db.q.QueuedEventKeys(ctx, pgdb.QueuedEventKeysParams{OrgID: oid, WebhookIds: webhookIDs, Keys: keys})
	if err != nil {
		return nil, fmt.Errorf("queued event keys: %w", err)
	}
	out := make(map[notify.EventKey]bool, len(rows))
	for _, r := range rows {
		out[notify.EventKey{WebhookID: r.WebhookID, Key: r.IdempotencyKey}] = true
	}
	return out, nil
}

// RecordDroppedEvents adds d.Attempts to the webhook's drop marker row of d.IdempotencyKey, creating it.
func (db *DB) RecordDroppedEvents(ctx context.Context, d notify.Delivery) error {
	oid, err := orgOnly(d.OrgID)
	if err != nil {
		return err
	}
	n := int16(min(d.Attempts, 32767))
	err = db.q.RecordDroppedEvents(ctx, pgdb.RecordDroppedEventsParams{OrgID: oid, ChannelID: int8p(d.ChannelID),
		Event: d.Event, Kind: d.Kind, Target: d.Target, Attempts: n,
		Error: strings.ReplaceAll(d.Error, "{n}", strconv.Itoa(int(n))), ErrorTemplate: d.Error,
		WebhookID: int8p(d.WebhookID), IdempotencyKey: pgtype.Text{String: d.IdempotencyKey, Valid: true}})
	if err != nil {
		return notifyErr("record dropped events", err)
	}
	return nil
}

var _ notify.EventStore = (*DB)(nil)
