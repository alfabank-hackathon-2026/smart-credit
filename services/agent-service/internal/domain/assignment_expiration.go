package domain

import "time"

const (
	StatusExpired      = "EXPIRED"
	ReasonOfferTimeout = "OFFER_TIMEOUT"
)

func (a Assignment) Expire(now time.Time) (Assignment, bool) {
	if a.Status != StatusOffered || now.Before(a.ExpiresAt) {
		return Assignment{}, false
	}

	a.Status = StatusExpired
	a.Reason = ReasonOfferTimeout
	a.Version++

	return a, true
}
