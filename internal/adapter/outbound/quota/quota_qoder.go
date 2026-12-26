package quota

import (
	"context"
	"fmt"
	"net/http"
	"time"
)

// qoderNever is Qoder's "never expires" timestamp (year 9999).
const qoderNever = 253402214400000

// qoder reads the credits of a Qoder account (9router usage/misc.js).
func (f *Fetcher) qoder(ctx context.Context, provider, key string) result {
	if key == "" {
		return result{"message": "Qoder usage unavailable: no access token"}
	}
	r, err := f.call(ctx, http.MethodGet, f.url(provider), key, map[string]string{"Accept": "application/json"})
	switch {
	case err != nil:
		return result{"message": "Qoder connected. Unable to fetch usage: " + err.Error()}
	case r.status >= 400:
		return result{"message": fmt.Sprintf("Qoder connected. Usage fetch returned %d.", r.status)}
	case r.json == nil:
		return result{"message": "Qoder connected. Usage response was not JSON."}
	}
	num := func(v any) float64 { n, _ := v.(float64); return n }
	var resetAt, expires any
	never := false
	if ms := num(r.json["expiresAt"]); ms > 0 {
		expires = ms
		if never = ms == qoderNever; !never {
			resetAt = time.UnixMilli(int64(ms)).UTC().Format(time.RFC3339)
		}
	}
	row := func(q map[string]any, reset any, never bool) map[string]any {
		return map[string]any{"total": num(q["total"]), "used": num(q["used"]), "remaining": num(q["remaining"]),
			"unit": firstStr(str(q["unit"]), "credits"), "resetAt": reset, "neverExpires": never}
	}
	qs := quotas{"user": row(obj(r.json["userQuota"]), resetAt, never), "organization": row(obj(r.json["orgResourcePackage"]), resetAt, never)}
	if add := obj(r.json["addOnQuota"]); num(add["total"]) > 0 {
		extra := row(add, nil, false) // grants expire on their own dates, unknown here
		extra["detailUrl"] = add["detailUrl"]
		qs["addOn"] = extra
	}
	return result{"quotas": qs, "totalUsagePercentage": num(r.json["totalUsagePercentage"]),
		"isQuotaExceeded": r.json["isQuotaExceeded"] == true, "expiresAt": expires}
}
