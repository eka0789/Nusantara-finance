package metrics

import (
	"strconv"
	"time"

	"github.com/gin-gonic/gin"
)

// HTTPMiddleware instruments every HTTP request with RED metrics:
// http_requests_total{service,method,route,status}, http_request_duration_seconds
// {service,method,route} and http_requests_in_flight. The route label uses the
// matched Gin route template (never the raw path) to keep cardinality bounded;
// unmatched requests are labelled route="unmatched". The scrape path itself is
// skipped so scrapes never inflate request metrics.
func (m *Metrics) HTTPMiddleware(serviceName, scrapePath string) gin.HandlerFunc {
	return func(c *gin.Context) {
		if scrapePath != "" && c.Request.URL.Path == scrapePath {
			c.Next()
			return
		}
		start := time.Now()
		m.HTTPInFlight.Inc()
		defer m.HTTPInFlight.Dec()

		c.Next()

		route := c.FullPath()
		if route == "" {
			route = "unmatched"
		}
		method := c.Request.Method
		status := c.Writer.Status()
		m.HTTPRequests.WithLabelValues(serviceName, method, route, strconv.Itoa(status)).Inc()
		m.HTTPDuration.WithLabelValues(serviceName, method, route).Observe(time.Since(start).Seconds())
	}
}
