package billing

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// Entitlement is the billing-service view of a subject's current plan.
type Entitlement struct {
	Subject    string `json:"subject"`
	ProductID  string `json:"productId"`
	Tier       string `json:"tier"`
	MaxDevices int    `json:"maxDevices"`
}

// Lookup resolves the current Askable plan for a subject.
type Lookup interface {
	Entitlement(ctx context.Context, subject string) (Entitlement, error)
}

// Client calls billing-service internal entitlement API.
type Client struct {
	origin string
	token  string
	http   *http.Client
}

// NewClient constructs a billing entitlement client. origin and token must both be set.
func NewClient(origin, token string) *Client {
	return &Client{
		origin: strings.TrimRight(strings.TrimSpace(origin), "/"),
		token:  strings.TrimSpace(token),
		http:   &http.Client{Timeout: 8 * time.Second},
	}
}

// Entitlement fetches GET /internal/v1/entitlements/{subject}?productId=askable.
func (c *Client) Entitlement(ctx context.Context, subject string) (Entitlement, error) {
	if c == nil || c.origin == "" || c.token == "" {
		return Entitlement{}, fmt.Errorf("billing lookup is not configured")
	}
	endpoint := c.origin + "/internal/v1/entitlements/" + url.PathEscape(subject) + "?productId=askable"
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return Entitlement{}, err
	}
	req.Header.Set("X-SG-Billing-Internal-Token", c.token)
	req.Header.Set("Accept", "application/json")
	resp, err := c.http.Do(req)
	if err != nil {
		return Entitlement{}, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	if err != nil {
		return Entitlement{}, err
	}
	if resp.StatusCode != http.StatusOK {
		return Entitlement{}, fmt.Errorf("billing entitlement HTTP %d", resp.StatusCode)
	}
	var ent Entitlement
	if err := json.Unmarshal(body, &ent); err != nil {
		return Entitlement{}, err
	}
	if ent.Tier == "" {
		ent.Tier = "free"
	}
	return ent, nil
}

// StaticLookup returns a fixed tier. Used when ASKABLE_DEV_PLAN is set.
type StaticLookup struct {
	Tier string
}

// Entitlement implements Lookup.
func (s StaticLookup) Entitlement(_ context.Context, subject string) (Entitlement, error) {
	tier := strings.ToLower(strings.TrimSpace(s.Tier))
	if tier == "" {
		tier = "free"
	}
	return Entitlement{Subject: subject, ProductID: "askable", Tier: tier}, nil
}

// QuotaBytes returns the cloud-sync storage quota for a plan.
// Free has no cloud sync. Pro is 100 MiB. Ultra is 1 GiB.
// An active Pro trial is reported by billing as tier "pro", so it uses the Pro quota.
func QuotaBytes(tier string) (enabled bool, quota int64) {
	switch strings.ToLower(strings.TrimSpace(tier)) {
	case "pro":
		return true, 100 << 20
	case "ultra":
		return true, 1 << 30
	default:
		return false, 0
	}
}
