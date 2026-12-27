//go:build meshdev

package worker

// Only in the isolated integration-test build. Never use real state directories
// with this executable. The fixture is fixed to loopback and has no proxy.
import (
	"net/http"
	"time"
)

type loopbackTransport struct{ base http.Transport }

func (l *loopbackTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	q := r.Clone(r.Context())
	q.URL.Scheme = "http"
	q.URL.Host = "127.0.0.1:18444"
	q.Host = q.URL.Host
	return l.base.RoundTrip(q)
}
func init() {
	egressV4.Transport = &loopbackTransport{}
	egressV6.Transport = &loopbackTransport{}
	official = &workBuddy{client: &http.Client{Transport: &loopbackTransport{}, Timeout: 15 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}
}
