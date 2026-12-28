package protocol

import "time"

// CheckinRequest binds a side effect to one owner, process and domestic day.
type CheckinRequest struct {
	Target CatalogRequest `json:"target"`
	Day    string         `json:"day"`
	Verify bool           `json:"verify"`
}

func (r CheckinRequest) Validate() error {
	_, err := time.Parse(time.DateOnly, r.Day)
	return valid(err == nil && r.Target.Validate() == nil)
}

func CheckinDay(t time.Time) string { return t.UTC().Add(8 * time.Hour).Format(time.DateOnly) }

// Do not forward free-form provider messages to the center.
type CheckinResult struct {
	State      string `json:"state"`
	RetryAfter int    `json:"retryAfter"`
}

func (r CheckinResult) Validate() error {
	return valid(member(r.State, "success", "already", "inactive", "unsupported", "unknown", "temporary", "denied", "limited", "auth", "restricted", "failed", "unsigned") && r.RetryAfter >= 0 && r.RetryAfter <= 2147483647)
}
func (r CheckinResult) Done() bool { return r.State == "success" || r.State == "already" }
