package catalogrepository

import (
	"context"
	"errors"
	"os"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"google.golang.org/protobuf/proto"

	commonpb "github.com/alfabank-hackathon-2026/smart-credit/proto/gen/go/common"
	eventspb "github.com/alfabank-hackathon-2026/smart-credit/proto/gen/go/events"
	"github.com/alfabank-hackathon-2026/smart-credit/services/bank-service/internal/infra/transaction"
)

const (
	createTestProductsQuery = `CREATE TEMP TABLE products (LIKE public.products INCLUDING ALL)`
	createTestOutboxQuery   = `CREATE TEMP TABLE outbox (LIKE public.outbox INCLUDING ALL)`
	createTestStateQuery    = `CREATE TEMP TABLE catalog_publication (LIKE public.catalog_publication INCLUDING ALL)`
	insertTestProductQuery  = `
INSERT INTO products (id, version, code, name, description, purpose_tags,
    required_document_types, min_amount_kopecks, max_amount_kopecks,
    min_term_months, max_term_months, indicative_rate_bps, is_active)
VALUES ($1, 1, $2, $3, 'Описание', ARRAY['WORKING_CAPITAL'],
    ARRAY['BANK_STATEMENT'], 100000000, 500000000, 6, 24, 1650, $4)`
)

const selectTestEventQuery = `
SELECT aggregate_version, payload
FROM outbox
WHERE aggregate_id = 'catalog'
ORDER BY aggregate_version DESC
LIMIT 1`

const (
	countTestEventsQuery       = `SELECT count(*) FROM outbox WHERE aggregate_id = 'catalog'`
	deactivateTestProductQuery = `UPDATE products SET is_active = false WHERE id = $1`
)

func TestPublishesFullCatalogOnlyWhenChanged(t *testing.T) {
	databaseURL := os.Getenv("BANK_DATABASE_URL")
	if databaseURL == "" {
		t.Skip("BANK_DATABASE_URL is not set")
	}
	ctx := context.Background()
	conn, err := pgx.Connect(ctx, databaseURL)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close(ctx) }()
	for _, query := range []string{createTestProductsQuery, createTestOutboxQuery, createTestStateQuery} {
		if _, err := conn.Exec(ctx, query); err != nil {
			t.Fatal(err)
		}
	}
	repository := New(conn, transaction.New(conn))

	if products := assertCatalogPublished(t, ctx, conn, repository, true, 1, 1).GetProductCatalogPublished().GetProducts(); len(products) != 0 {
		t.Fatalf("initial catalog has %d products", len(products))
	}
	firstID, secondID, inactiveID := uuid.New(), uuid.New(), uuid.New()
	for _, product := range []struct {
		id     uuid.UUID
		code   string
		active bool
	}{{firstID, "WORKING", true}, {secondID, "FLEX", true}, {inactiveID, "HIDDEN", false}} {
		if _, err := conn.Exec(ctx, insertTestProductQuery, product.id, product.code, product.code, product.active); err != nil {
			t.Fatal(err)
		}
	}
	active, err := repository.ListActive(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(active) != 2 || active[0].GetCode() != "FLEX" || active[1].GetCode() != "WORKING" ||
		active[1].GetProductId() != firstID.String() || active[1].GetVersion() != 1 ||
		active[1].GetMaxAmount().GetAmountKopecks() != 500000000 {
		t.Fatalf("active bank products = %+v", active)
	}
	assertPublicationRollback(t, ctx, conn, repository)
	products := assertCatalogPublished(t, ctx, conn, repository, true, 2, 2).GetProductCatalogPublished().GetProducts()
	if len(products) != 2 || products[0].GetCode() != "FLEX" || products[1].GetCode() != "WORKING" ||
		products[1].GetProductId() != firstID.String() || products[1].GetVersion() != 1 ||
		products[1].GetMinAmount().GetCurrency() != "RUB" ||
		len(products[1].GetFinancingModes()) != 0 || len(products[1].GetSecurityKinds()) != 0 ||
		products[1].GetPurposeTags()[0] != commonpb.PurposeTag_PURPOSE_TAG_WORKING_CAPITAL ||
		products[1].GetRequiredDocumentTypes()[0] != commonpb.DocumentType_DOCUMENT_TYPE_BANK_STATEMENT {
		t.Fatalf("unexpected public products: %+v", products)
	}
	assertCatalogPublished(t, ctx, conn, repository, false, 2, 2)
	assertCapabilitiesPublished(t, ctx, conn, repository, secondID)

	if _, err := conn.Exec(ctx, deactivateTestProductQuery, firstID); err != nil {
		t.Fatal(err)
	}
	products = assertCatalogPublished(t, ctx, conn, repository, true, 4, 4).GetProductCatalogPublished().GetProducts()
	if len(products) != 1 || products[0].GetProductId() != secondID.String() {
		t.Fatalf("catalog did not remove inactive product: %+v", products)
	}
	repository = New(conn, transaction.New(conn))
	assertCatalogPublished(t, ctx, conn, repository, false, 4, 4)
}

func assertCatalogPublished(t *testing.T, ctx context.Context, conn *pgx.Conn, repository *Repository, want bool, version, count int64) *eventspb.Event {
	t.Helper()
	changed, err := repository.RunOnce(ctx)
	if err != nil || changed != want {
		t.Fatalf("RunOnce changed=%v, want=%v, err=%v", changed, want, err)
	}
	var gotCount int64
	if err := conn.QueryRow(ctx, countTestEventsQuery).Scan(&gotCount); err != nil || gotCount != count {
		t.Fatalf("outbox count=%d, want=%d, err=%v", gotCount, count, err)
	}
	var gotVersion int64
	var payload []byte
	if err := conn.QueryRow(ctx, selectTestEventQuery).Scan(&gotVersion, &payload); err != nil {
		t.Fatal(err)
	}
	var event eventspb.Event
	if err := proto.Unmarshal(payload, &event); err != nil {
		t.Fatal(err)
	}
	if gotVersion != version || event.GetAggregateVersion() != version ||
		event.GetAggregateType() != "CATALOG" || event.GetAggregateId() != "catalog" ||
		event.GetProductCatalogPublished() == nil {
		t.Fatalf("invalid catalog event: %+v", &event)
	}
	return &event
}

func TestProductCreditCapabilitiesConstraints(t *testing.T) {
	databaseURL := os.Getenv("BANK_DATABASE_URL")
	if databaseURL == "" {
		t.Skip("BANK_DATABASE_URL is not set")
	}
	ctx := context.Background()
	conn, err := pgx.Connect(ctx, databaseURL)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close(ctx) }()
	if _, err := conn.Exec(ctx, createTestProductsQuery); err != nil {
		t.Fatal(err)
	}
	id := uuid.New()
	if _, err := conn.Exec(ctx, insertTestProductQuery, id, "CAPABILITIES", "Capabilities", true); err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct {
		name, modes, securities string
		valid                   bool
	}{
		{"legacy", "NULL", "NULL", true},
		{"single unsecured", "ARRAY['SINGLE']", "ARRAY[]::text[]", true},
		{"line secured", "ARRAY['NON_REVOLVING_LINE']", "ARRAY['GUARANTEE','COLLATERAL']", true},
		{"empty modes", "ARRAY[]::text[]", "NULL", false},
		{"unknown mode", "ARRAY['REVOLVING_LINE']", "NULL", false},
		{"null mode", "ARRAY['SINGLE',NULL]", "NULL", false},
		{"unknown security", "ARRAY['SINGLE']", "ARRAY['OTHER']", false},
		{"null security", "NULL", "ARRAY['GUARANTEE',NULL]", false},
	} {
		t.Run(test.name, func(t *testing.T) {
			_, err := conn.Exec(ctx, "UPDATE products SET financing_modes="+test.modes+", security_kinds="+test.securities+" WHERE id=$1", id)
			if test.valid {
				if err != nil {
					t.Fatal(err)
				}
				return
			}
			var pgerr *pgconn.PgError
			if !errors.As(err, &pgerr) || pgerr.Code != "23514" {
				t.Fatalf("want check violation, got %v", err)
			}
		})
	}
}

func TestConcurrentCatalogPublicationCreatesOneEvent(t *testing.T) {
	databaseURL := os.Getenv("BANK_DATABASE_URL")
	if databaseURL == "" {
		t.Skip("BANK_DATABASE_URL is not set")
	}
	ctx := t.Context()
	first, err := pgx.Connect(ctx, databaseURL)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = first.Close(context.Background()) }()
	schema := pgx.Identifier{"catalog_test_" + uuid.New().String()}.Sanitize()
	if _, err := first.Exec(ctx, "CREATE SCHEMA "+schema); err != nil {
		t.Fatal(err)
	}
	defer func() { _, _ = first.Exec(context.Background(), "DROP SCHEMA "+schema+" CASCADE") }()
	if _, err := first.Exec(ctx, "SET search_path TO "+schema); err != nil {
		t.Fatal(err)
	}
	for _, query := range []string{
		"CREATE TABLE products (LIKE public.products INCLUDING ALL)",
		"CREATE TABLE outbox (LIKE public.outbox INCLUDING ALL)",
		"CREATE TABLE catalog_publication (LIKE public.catalog_publication INCLUDING ALL)",
	} {
		if _, err := first.Exec(ctx, query); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := first.Exec(ctx, insertTestProductQuery, uuid.New(), "CONCURRENT", "Concurrent", true); err != nil {
		t.Fatal(err)
	}
	second, err := pgx.Connect(ctx, databaseURL)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = second.Close(context.Background()) }()
	if _, err := second.Exec(ctx, "SET search_path TO "+schema); err != nil {
		t.Fatal(err)
	}
	type result struct {
		changed bool
		err     error
	}
	results := make(chan result, 2)
	start := make(chan struct{})
	for _, conn := range []*pgx.Conn{first, second} {
		go func() {
			<-start
			changed, err := New(conn, transaction.New(conn)).RunOnce(ctx)
			results <- result{changed, err}
		}()
	}
	close(start)
	changes := 0
	for range 2 {
		got := <-results
		if got.err != nil {
			t.Fatal(got.err)
		}
		if got.changed {
			changes++
		}
	}
	if changes != 1 {
		t.Fatalf("changed publishers=%d, want 1", changes)
	}
	assertCatalogPublished(t, ctx, first, New(first, transaction.New(first)), false, 1, 1)
}

func assertPublicationRollback(t *testing.T, ctx context.Context, conn *pgx.Conn, repository *Repository) {
	t.Helper()
	if _, err := conn.Exec(ctx, `ALTER TABLE outbox ADD CONSTRAINT fail_publication CHECK (aggregate_version <> 2)`); err != nil {
		t.Fatal(err)
	}
	if _, err := repository.RunOnce(ctx); err == nil {
		t.Fatal("publication should fail when outbox rejects the event")
	}
	var savedVersion, events int64
	if err := conn.QueryRow(ctx, `SELECT version, (SELECT count(*) FROM outbox) FROM catalog_publication`).Scan(&savedVersion, &events); err != nil || savedVersion != 1 || events != 1 {
		t.Fatalf("failed publication changed state: version=%d events=%d err=%v", savedVersion, events, err)
	}
	if _, err := conn.Exec(ctx, `ALTER TABLE outbox DROP CONSTRAINT fail_publication`); err != nil {
		t.Fatal(err)
	}
}

func assertCapabilitiesPublished(t *testing.T, ctx context.Context, conn *pgx.Conn, repository *Repository, secondID uuid.UUID) {
	t.Helper()
	if _, err := conn.Exec(ctx, deactivateTestProductQuery, secondID); err != nil {
		t.Fatal(err)
	}
	if _, err := conn.Exec(ctx, `INSERT INTO products (id,version,code,name,description,purpose_tags,required_document_types,min_amount_kopecks,max_amount_kopecks,min_term_months,max_term_months,indicative_rate_bps,is_active,financing_modes,security_kinds)
 SELECT id,2,code,name,description,purpose_tags,required_document_types,min_amount_kopecks,max_amount_kopecks,min_term_months,max_term_months,indicative_rate_bps,true,ARRAY['SINGLE','NON_REVOLVING_LINE'],ARRAY['GUARANTEE','COLLATERAL'] FROM products WHERE id=$1 AND version=1`, secondID); err != nil {
		t.Fatal(err)
	}
	products := assertCatalogPublished(t, ctx, conn, repository, true, 3, 3).GetProductCatalogPublished().GetProducts()
	if got := products[0]; len(got.GetFinancingModes()) != 2 || got.GetFinancingModes()[1] != commonpb.FinancingMode_FINANCING_MODE_NON_REVOLVING_LINE || len(got.GetSecurityKinds()) != 2 || got.GetSecurityKinds()[1] != commonpb.SecurityKind_SECURITY_KIND_COLLATERAL {
		t.Fatalf("missing credit capabilities: %+v", got)
	}
	assertCatalogPublished(t, ctx, conn, repository, false, 3, 3)
	active, err := repository.ListActive(ctx)
	if err != nil || len(active) != 2 || !proto.Equal(active[0], products[0]) || products[0].GetVersion() != 2 {
		t.Fatalf("bank catalog differs from versioned event: %v, err=%v", active, err)
	}
}
