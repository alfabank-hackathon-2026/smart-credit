package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"regexp"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"google.golang.org/protobuf/types/known/timestamppb"

	partnerpb "github.com/alfabank-hackathon-2026/smart-credit/proto/gen/go/partner"
	domain "github.com/alfabank-hackathon-2026/smart-credit/services/bank-service/internal/domain/loan"
	loanrepo "github.com/alfabank-hackathon-2026/smart-credit/services/bank-service/internal/repository/loan"
	"github.com/alfabank-hackathon-2026/smart-credit/services/bank-service/internal/settlement"
	servicing "github.com/alfabank-hackathon-2026/smart-credit/services/bank-service/internal/usecase/loan"
)

// runPartner is an explicit synthetic prepared contract, not an origination path.
// Servicing, posting, qualification and publishing use the production use cases.
func runPartner(application, partner, partnerCase, originator, org, user, inn, fixed string) error {
	for _, id := range []string{partner, partnerCase, originator} {
		v, e := uuid.Parse(id)
		if e != nil || v == uuid.Nil {
			return errors.New("partner-id, case-id and originating-agent-id must be UUIDs")
		}
	}
	ids := []*string{&application, &org, &user}
	for _, id := range ids {
		if *id == "" {
			*id = uuid.NewString()
		}
		v, e := uuid.Parse(*id)
		if e != nil || v == uuid.Nil {
			return errors.New("invalid prepared application/org/user UUID")
		}
	}
	if !regexp.MustCompile(`^[0-9]{10}([0-9]{2})?$`).MatchString(inn) {
		return errors.New("invalid INN")
	}
	now := time.Now().UTC()
	fixedAt := now
	if fixed != "" {
		var err error
		fixedAt, err = time.Parse(time.RFC3339, fixed)
		if err != nil || fixedAt.After(now) {
			return errors.New("fixed-at must be a past RFC3339 timestamp")
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	db, err := pgx.Connect(ctx, os.Getenv("BANK_DATABASE_URL"))
	if err != nil {
		return errors.New("cannot connect using BANK_DATABASE_URL")
	}
	defer db.Close(ctx)
	app := uuid.MustParse(application)
	var loan uuid.UUID
	err = pgx.BeginFunc(ctx, db, func(tx pgx.Tx) error {
		product, decision, offer := uuid.New(), uuid.New(), uuid.New()
		_, err := tx.Exec(ctx, `INSERT INTO cases(id,org_id,client_user_id,product_id,product_version,product_name,company_inn,company_name,company_snapshot,application_snapshot,requested_amount_kopecks,requested_term_months,purpose_tag,status,client_event_version) VALUES($1,$2,$3,$4,1,'Prepared partner credit line',$5,'Synthetic prepared borrower','{}','{}',100000000,12,'WORKING_CAPITAL','SIGNING',1)`, app, org, user, product, inn)
		if err != nil {
			return err
		}
		a := &partnerpb.Attribution{CaseId: partnerCase, ApplicationId: application, PartnerId: partner, OriginatingAgentId: originator, FixedAt: timestamppb.New(fixedAt), Channel: partnerpb.Attribution_AGENT}
		if err = settlement.Capture(ctx, tx, a, inn); err != nil {
			return err
		}
		if _, err = tx.Exec(ctx, `INSERT INTO decisions(id,case_id,actor_type,outcome) VALUES($1,$2,'SYSTEM','APPROVE')`, decision, app); err != nil {
			return err
		}
		terms := domain.SingleTerms()
		terms.Mode = domain.ModeLine
		deadline := domain.Day(now.AddDate(0, 6, 0))
		terms.Deadline = &deadline
		b, err := json.Marshal(terms)
		if err != nil {
			return err
		}
		if _, err = tx.Exec(ctx, `INSERT INTO offers(id,case_id,decision_id,kind,product_id,product_version,product_name,amount_kopecks,term_months,rate_bps,status,expires_at,credit_terms,signed_at) VALUES($1,$2,$3,'OFFER',$4,1,'Prepared partner line',100000000,12,1200,'SIGNED',now()+interval '1 day',$5,now())`, offer, app, decision, product, b); err != nil {
			return err
		}
		if _, err = tx.Exec(ctx, `INSERT INTO audit_log(id,case_id,case_version,action,actor_type,reason) VALUES($1,$2,1,'SYNTHETIC_PREPARED_CONTRACT','SYSTEM','Explicit partner-empty demo fixture')`, uuid.New(), app); err != nil {
			return err
		}
		loan, err = servicing.OpenSigned(ctx, loanrepo.New(tx), app, now, application)
		return err
	})
	if err != nil {
		return err
	}
	result := map[string]string{"application_id": application, "loan_id": loan.String(), "org_id": org, "client_user_id": user, "partner_id": partner, "case_id": partnerCase, "originating_agent_id": originator, "borrower_key": settlement.BorrowerKey(inn), "fixed_at": fixedAt.Format(time.RFC3339)}
	b, err := json.Marshal(result)
	if err != nil {
		return err
	}
	fmt.Println(string(b))
	return nil
}
