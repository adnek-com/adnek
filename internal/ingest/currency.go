package ingest

import (
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promauto"

	"github.com/adnek-com/adnek/internal/event"
	"github.com/adnek-com/adnek/internal/fx"
)

// Rates converts between currencies (fx.Rates in production).
type Rates interface {
	Rate(from, to string, day time.Time) (float64, bool)
}

var unconvertedTotal = promauto.NewCounter(prometheus.CounterOpts{
	Name: "adnek_ingest_unconverted_total",
	Help: "Ecommerce or subscription amounts stored as 0 because no exchange rate was found for their currency.",
})

// ConvertCurrencies makes the worker convert amounts the collector accepted in another currency than the site's
// (docs/tracking/README.md "Ecommerce"); without it they are stored as 0 with their original amount.
func (w *Worker) ConvertCurrencies(r Rates) *Worker {
	w.fx = r
	return w
}

// convert converts, in place, the amounts of the events whose Ecommerce part is still in its original currency
// (OriginalCurrency set, FXRate 0) with the rate of the event's UTC day.
func (w *Worker) convert(batch []event.Raw) {
	for i := range batch {
		ec := batch[i].Ecommerce
		if ec == nil || ec.OriginalCurrency == "" || ec.FXRate != 0 {
			continue
		}
		rate, ok := 0.0, false
		if w.fx != nil {
			rate, ok = w.fx.Rate(ec.OriginalCurrency, ec.Currency, batch[i].Timestamp)
		}
		if !ok {
			rate = 0
			unconvertedTotal.Inc()
			w.log.Warn("no exchange rate, amount stored as 0", "site", batch[i].SiteID, "from", ec.OriginalCurrency, "to", ec.Currency)
		}
		convertAmounts(ec, rate)
	}
}

// convertAmounts converts every amount of ec with rate and records the original revenue and the rate.
func convertAmounts(ec *event.Ecommerce, rate float64) {
	ec.OriginalRevenue, ec.FXRate = ec.Revenue, rate
	for _, v := range []*float64{&ec.Revenue, &ec.Subtotal, &ec.Tax, &ec.Shipping, &ec.Discount} {
		*v = fx.Convert(*v, rate)
	}
	for j := range ec.Items {
		ec.Items[j].Price = fx.Convert(ec.Items[j].Price, rate)
	}
}
