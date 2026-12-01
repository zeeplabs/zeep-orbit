package github

import "github.com/prometheus/client_golang/prometheus"

// writeRequestsTotal counts the authenticated GitHub API requests that change
// something (every method but GET and HEAD), whether or not they succeed. It
// calibrates the write budget of the builder's GitHub sync (ai-builder-github-
// sync design section 7): a commit is several requests (blobs, tree, commit,
// ref), so the count is per request, not per commit. It has no labels.
var writeRequestsTotal = prometheus.NewCounter(prometheus.CounterOpts{
	Name: "builder_github_write_requests_total",
	Help: "GitHub API write requests (POST, PATCH, PUT, DELETE) made with an installation token",
})

// Collectors returns the Prometheus collectors of this package, for the server
// to register next to its own.
func Collectors() []prometheus.Collector {
	return []prometheus.Collector{writeRequestsTotal}
}

// countWrite counts a request by its method; reads are not counted.
func countWrite(method string) {
	switch method {
	case "GET", "HEAD", "":
		return
	}
	writeRequestsTotal.Inc()
}
