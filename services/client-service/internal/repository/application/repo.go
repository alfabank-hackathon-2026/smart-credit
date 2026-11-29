package application

import "github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/storage"

type Repository struct {
	analysisMode string
	db           DB
	storage      storage.Store
}

func (r *Repository) WithDocumentAnalysis(mode string) *Repository {
	r.analysisMode = mode
	return r
}

func New(db DB, stores ...storage.Store) *Repository {
	var store storage.Store
	if len(stores) > 0 {
		store = stores[0]
	}
	return &Repository{db: db, storage: store}
}

const (
	statusOfferAvailable   = "OFFER_AVAILABLE"
	statusTermsNegotiation = "TERMS_NEGOTIATION"
)
