package events

import (
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promauto"
)

// streams is how many tabs hold a stream open on this instance.
var streams = promauto.NewGauge(prometheus.GaugeOpts{
	Name: "hearth_event_streams", Help: "Open server-sent event streams on this instance.",
})
