package sites

import (
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"
)

// Calculated metric operations and formats.
const (
	CalcRatio      = "ratio"
	CalcDifference = "difference"

	CalcNumber   = "number"
	CalcPercent  = "percent"
	CalcCurrency = "currency"
)

// Calculated metric limits (mirrored by CHECK constraints in the calculated_metrics table).
const (
	MaxCalcName     = 100
	MaxCalcMetricID = 200
	// CalcPrefix starts the metric id of a calculated metric: calc:<id>.
	CalcPrefix = "calc:"
)

var (
	// ErrCalcNotFound means the calculated metric does not exist in the org.
	ErrCalcNotFound = errors.New("calculated metric not found")
	// ErrCalcExists means the org already has a calculated metric with that name.
	ErrCalcExists = errors.New("a calculated metric with this name already exists")
	// ErrInvalidCalc wraps every CalculatedMetric.Validate error.
	ErrInvalidCalc = errors.New("invalid calculated metric")
)

// CalculatedMetric is an org's saved formula over two metrics of the semantic catalog, queried as calc:<id>.
type CalculatedMetric struct {
	ID        int64     `json:"id"`
	OrgID     uint32    `json:"-"`
	Name      string    `json:"name" doc:"Display name, unique per organization (1-100 characters)."`
	Op        string    `json:"op" enum:"ratio,difference" doc:"ratio: metric_a / metric_b (null where metric_b is 0); difference: metric_a - metric_b."`
	MetricA   string    `json:"metric_a" doc:"First metric id from the catalog: a built-in metric, goal:<id>:<kind> or sum:/avg:props.<key>."`
	MetricB   string    `json:"metric_b" doc:"Second metric id, as metric_a."`
	Format    string    `json:"format" enum:"number,percent,currency" doc:"number; percent (a ratio is multiplied by 100); currency (site currency)."`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

// MetricID is the query metric id of m.
func (m CalculatedMetric) MetricID() string { return fmt.Sprintf("%s%d", CalcPrefix, m.ID) }

// Validate trims the name and metric ids in place and checks the fields' shape; whether the metric ids exist is
// the semantic layer's call (semantic.Catalog.KnownMetric). Errors wrap ErrInvalidCalc.
func (m *CalculatedMetric) Validate() error {
	m.Name, m.MetricA, m.MetricB = strings.TrimSpace(m.Name), strings.TrimSpace(m.MetricA), strings.TrimSpace(m.MetricB)
	bad := func(format string, a ...any) error {
		return fmt.Errorf("%w: %s", ErrInvalidCalc, fmt.Sprintf(format, a...))
	}
	switch {
	case m.Name == "" || utf8.RuneCountInString(m.Name) > MaxCalcName:
		return bad("name must be 1-%d characters", MaxCalcName)
	case m.Op != CalcRatio && m.Op != CalcDifference:
		return bad("op must be ratio or difference")
	case m.Format != CalcNumber && m.Format != CalcPercent && m.Format != CalcCurrency:
		return bad("format must be number, percent or currency")
	}
	for _, id := range []string{m.MetricA, m.MetricB} {
		switch {
		case id == "" || len(id) > MaxCalcMetricID:
			return bad("metric ids must be 1-%d characters", MaxCalcMetricID)
		case strings.HasPrefix(id, CalcPrefix):
			return bad("a calculated metric cannot use another calculated metric")
		}
	}
	return nil
}
