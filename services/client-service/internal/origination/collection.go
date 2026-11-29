package origination

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/alfabank-hackathon-2026/smart-credit/pkg/api/common"
	api "github.com/alfabank-hackathon-2026/smart-credit/pkg/api/partner"
	"github.com/alfabank-hackathon-2026/smart-credit/pkg/partnercheck"
	"github.com/alfabank-hackathon-2026/smart-credit/pkg/partnerstream"
	pb "github.com/alfabank-hackathon-2026/smart-credit/proto/gen/go/partner"
	gen "github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/generated/origination"
	"github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/http/etag"
	"github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/model"
)

type linked struct {
	generic                         bool
	inactive                        bool
	app, org, caseID, help, partner uuid.UUID
	direct, allowed                 []string
	revision                        int64
	agent, assignment, grant        *uuid.UUID
}

func lockLink(ctx context.Context, tx pgx.Tx, id uuid.UUID, byCase bool) (linked, error) {
	var l linked
	col := "application_id"
	if byCase {
		col = "case_id"
	}
	// Ordinary submit/cancel also start by locking the application. Use the
	// same order for incoming bank requests and scoped collection mutations.
	var locked uuid.UUID
	if err := tx.QueryRow(ctx, `SELECT a.id FROM applications a JOIN partner_applications p ON p.application_id=a.id WHERE p.`+col+`=$1 FOR UPDATE OF a`, id).Scan(&locked); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return lockAssistanceLink(ctx, tx, id, byCase)
		}
		return l, err
	}
	err := tx.QueryRow(ctx, `SELECT application_id,org_id,case_id,assistance_id,partner_id,direct_items,allowed_items,access_revision FROM partner_applications WHERE `+col+`=$1 FOR UPDATE`, id).Scan(&l.app, &l.org, &l.caseID, &l.help, &l.partner, &l.direct, &l.allowed, &l.revision)
	if err != nil {
		return l, err
	}
	var representation *uuid.UUID
	if err = tx.QueryRow(ctx, `SELECT representation_id FROM partner_applications WHERE application_id=$1`, l.app).Scan(&representation); err != nil {
		return l, err
	}
	if representation != nil {
		if err = lockRepresentation(ctx, tx, *representation, l.org, l.partner, l.caseID); err != nil {
			var p problem
			if !errors.As(err, &p) {
				return l, err
			}
			l.inactive = true
		}
	}
	err = tx.QueryRow(ctx, `SELECT g.agent_id,g.assignment_id,g.id FROM client_assistance_grants g JOIN client_assistances a ON a.id=g.assistance_id WHERE g.assistance_id=$1 AND a.closed_at IS NULL AND g.revoked_at IS NULL FOR SHARE OF a,g`, l.help).Scan(&l.agent, &l.assignment, &l.grant)
	if errors.Is(err, pgx.ErrNoRows) {
		err = nil
	}
	return l, err
}

func (l linked) authorize(p model.Principal, agency uuid.UUID) error {
	if p.Role == roleAgent && !l.inactive && agency == l.partner && l.agent != nil && *l.agent == p.UserID {
		return nil
	}
	if p.Role == roleClient && l.org == p.OrgID {
		return nil
	}
	return missing
}

type task struct {
	bankRequest  *uuid.UUID
	item         api.CollectionItemSpec
	rev, version int64
	delegated    *uuid.UUID
	answered     bool
}

func readTask(ctx context.Context, tx pgx.Tx, app uuid.UUID, key string) (task, error) {
	var t task
	err := tx.QueryRow(ctx, `SELECT selector,revision,version,delegated_agent,answered,bank_request_id FROM partner_collection_tasks WHERE application_id=$1 AND requirement_id=$2 FOR UPDATE`, app, key).Scan(&t.item, &t.rev, &t.version, &t.delegated, &t.answered, &t.bankRequest)
	return t, err
}

func (t task) public(l linked) api.CollectionTask {
	canDelegate := !t.answered && l.agent != nil && !slices.Contains(l.direct, t.item.RequirementId)
	v := api.CollectionTask{CanDelegate: &canDelegate, Item: t.item, Version: t.version, Status: "OPEN", Recipient: api.CollectionTaskRecipientBORROWERDIRECT}
	if t.answered {
		v.Status = "ANSWERED"
	}
	if l.agent != nil && t.delegated != nil && *l.agent == *t.delegated {
		v.Recipient = api.CollectionTaskRecipientASSIGNEDAGENT
	}
	return v
}

func agentTask(t api.CollectionTask) api.AgentCollectionTask {
	return api.AgentCollectionTask{Item: t.Item, Version: t.Version, Status: api.AgentCollectionTaskStatus(t.Status)}
}

func route(ctx context.Context, tx pgx.Tx, app uuid.UUID, t task) error {
	if t.bankRequest != nil {
		return nil
	}
	to := pb.CollectionRouted_BORROWER_DIRECT
	if t.delegated != nil {
		to = pb.CollectionRouted_ASSIGNED_AGENT
	}
	msg := &pb.CollectionRouted{ApplicationId: app.String(), RequirementId: t.item.RequirementId, RequestRevision: t.rev, TaskVersion: t.version, Recipient: to}
	return partnerstream.Enqueue(ctx, tx, intakeClient, &pb.PartnerEvent{AggregateId: app.String(), Payload: &pb.PartnerEvent_CollectionRouted{CollectionRouted: msg}})
}

func (s *Service) request(ctx context.Context, msg *pb.CollectionRequested) error {
	app, err := checkedID(msg.ApplicationId)
	if err != nil {
		return err
	}
	item, err := partnercheck.FromProto(msg.Item)
	if err != nil || msg.RequestRevision <= 0 {
		return invalidItem
	}
	return pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		l, err := lockLink(ctx, tx, app, false)
		if err != nil {
			return err
		}
		t, err := readTask(ctx, tx, app, item.RequirementId)
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		if t.rev >= msg.RequestRevision {
			return nil
		}
		t.item = item
		t.rev = msg.RequestRevision
		t.version++
		t.answered = false
		t.delegated = nil
		if slices.Contains(l.allowed, item.RequirementId) && !slices.Contains(l.direct, item.RequirementId) {
			t.delegated = l.agent
		}
		_, err = tx.Exec(ctx, `INSERT INTO partner_collection_tasks(application_id,requirement_id,selector,revision,version,delegated_agent) VALUES($1,$2,$3,$4,$5,$6)
          ON CONFLICT(application_id,requirement_id) DO UPDATE SET selector=excluded.selector,revision=excluded.revision,version=excluded.version,delegated_agent=excluded.delegated_agent,answered=false`, app, item.RequirementId, item, t.rev, t.version, t.delegated)
		if err != nil {
			return err
		}
		return route(ctx, tx, app, t)
	})
}

func (s *Service) list(w http.ResponseWriter, r *http.Request, id uuid.UUID, agency bool) {
	ctx := r.Context()
	p := actor(r)
	var member uuid.UUID
	if agency {
		var err error
		member, err = s.agentMembership(r, p)
		if err != nil {
			fail(w, r, err)
			return
		}
	}
	borrower := api.CollectionTaskList{Items: []api.CollectionTask{}}
	agent := api.AgentCollection{BankStatus: "COMPLETE", Tasks: []api.AgentCollectionTask{}}
	err := pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		l, err := lockLink(ctx, tx, id, agency)
		if err != nil {
			return err
		}
		if err = l.authorize(p, member); err != nil {
			return err
		}
		if err = s.syncStandardTasks(ctx, tx, l); err != nil {
			return err
		}
		rows, err := tx.Query(ctx, `SELECT selector,revision,version,delegated_agent,answered,bank_request_id FROM partner_collection_tasks WHERE application_id=$1 ORDER BY requirement_id`, l.app)
		if err != nil {
			return err
		}
		defer rows.Close()
		seen := map[string]bool{}
		for rows.Next() {
			var t task
			if err := rows.Scan(&t.item, &t.rev, &t.version, &t.delegated, &t.answered, &t.bankRequest); err != nil {
				return err
			}
			seen[t.item.RequirementId] = true
			v := t.public(l)
			if !t.answered {
				agent.BankStatus = "WAITING"
			}
			if agency {
				if v.Recipient == api.CollectionTaskRecipientASSIGNEDAGENT {
					agent.Tasks = append(agent.Tasks, agentTask(v))
				}
			} else {
				borrower.Items = append(borrower.Items, v)
			}
		}
		for _, key := range l.direct {
			if !seen[key] {
				agent.BankStatus = "WAITING"
				break
			}
		}
		return rows.Err()
	})
	if err != nil {
		fail(w, r, err)
		return
	}
	if agency {
		result(w, agent)
	} else {
		result(w, borrower)
	}
}

func (s *Service) GetAgentCollection(w http.ResponseWriter, r *http.Request, id uuid.UUID) {
	s.list(w, r, id, true)
}

func (s *Service) GetBorrowerCollection(w http.ResponseWriter, r *http.Request, id uuid.UUID) {
	s.list(w, r, id, false)
}

type mutation struct {
	id, key            uuid.UUID
	requirement, match string
	agency             bool
	access             *api.CollectionAccess
	upload             upload
}

func (s *Service) SetCollectionItemAccess(w http.ResponseWriter, r *http.Request, id uuid.UUID, key string, p gen.SetCollectionItemAccessParams) {
	var access api.CollectionAccess
	if readJSON(r, &access) != nil || !access.Recipient.Valid() {
		fail(w, r, invalid)
		return
	}
	s.mutate(w, r, mutation{id: id, key: p.IdempotencyKey, match: p.IfMatch, requirement: key, access: &access})
}

func (s *Service) AnswerBorrowerCollectionItem(w http.ResponseWriter, r *http.Request, id uuid.UUID, key string, p gen.AnswerBorrowerCollectionItemParams) {
	u, err := readAnswer(w, r)
	if err != nil {
		fail(w, r, err)
		return
	}
	s.mutate(w, r, mutation{id: id, key: p.IdempotencyKey, match: p.IfMatch, requirement: key, upload: u})
}

func (s *Service) AnswerAgentCollectionItem(w http.ResponseWriter, r *http.Request, id uuid.UUID, key string, p gen.AnswerAgentCollectionItemParams) {
	// The final transaction rechecks this scope after the body is received.
	u, err := readAnswer(w, r)
	if err != nil {
		fail(w, r, err)
		return
	}
	s.mutate(w, r, mutation{id: id, key: p.IdempotencyKey, match: p.IfMatch, requirement: key, agency: true, upload: u})
}

func (m mutation) authorize(ctx context.Context, tx pgx.Tx, p model.Principal, member uuid.UUID, s *Service) (linked, task, error) {
	l, err := lockLink(ctx, tx, m.id, m.agency)
	if err != nil {
		return l, task{}, err
	}
	if err = l.authorize(p, member); err != nil {
		return l, task{}, err
	}
	if err = s.syncStandardTasks(ctx, tx, l); err != nil {
		return l, task{}, err
	}
	t, err := readTask(ctx, tx, l.app, m.requirement)
	if err != nil {
		return l, t, err
	}
	if m.agency {
		if t.public(l).Recipient != api.CollectionTaskRecipientASSIGNEDAGENT {
			return l, t, missing
		}
		// Legacy consent may expose the delegated checklist, but does not by
		// itself authorize a bank response. Bind verified documentary authority.
		if err = LockAssistanceRepresentation(ctx, tx, l.org, l.help, l.partner); err != nil {
			return l, t, err
		}
	}
	return l, t, nil
}

func (s *Service) mutate(w http.ResponseWriter, r *http.Request, m mutation) {
	ctx := r.Context()
	p := actor(r)
	expected, err := etag.ParseIfMatch(m.match)
	if err != nil || m.key == uuid.Nil {
		fail(w, r, invalid)
		return
	}
	var member uuid.UUID
	if m.agency {
		member, err = s.agentMembership(r, p)
		if err != nil {
			fail(w, r, err)
			return
		}
	}
	if err := s.stageCollectionAnswer(ctx, &m, p, member, expected); err != nil {
		fail(w, r, err)
		return
	}
	var v api.CollectionTask
	err = pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		l, t, err := m.authorize(ctx, tx, p, member, s)
		if err != nil {
			return err
		}
		raw, err := json.Marshal([]any{m.match, m.access, m.upload.name, m.upload.text, sha256.Sum256(m.upload.data)})
		if err != nil {
			return err
		}
		digest := sha256.Sum256(raw)
		routeID := r.Method + " " + r.URL.Path
		var hash, body []byte
		err = tx.QueryRow(ctx, `SELECT request_hash,response_body FROM idempotency_keys WHERE actor_id=$1 AND route=$2 AND idempotency_key=$3`, p.UserID, routeID, m.key).Scan(&hash, &body)
		if err == nil {
			if !bytes.Equal(hash, digest[:]) {
				return conflict
			}
			return json.Unmarshal(body, &v)
		}
		if !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		if t.version != expected {
			return conflict
		}
		if err = s.applyCollectionMutation(ctx, tx, l, &t, p, m); err != nil {
			return err
		}
		t.version++
		_, err = tx.Exec(ctx, `UPDATE partner_collection_tasks SET version=$3,delegated_agent=$4,answered=$5 WHERE application_id=$1 AND requirement_id=$2`, l.app, m.requirement, t.version, t.delegated, t.answered)
		if err != nil {
			return err
		}
		if t.bankRequest != nil && m.access == nil {
			if err = s.completeStandardRequest(ctx, tx, l, *t.bankRequest, p); err != nil {
				return err
			}
		}
		if !l.generic && t.delegated == nil {
			_, err = tx.Exec(ctx, `UPDATE partner_applications SET allowed_items=array_remove(allowed_items,$2),direct_items=CASE WHEN $2=ANY(direct_items) THEN direct_items ELSE array_append(direct_items,$2) END WHERE application_id=$1`, l.app, m.requirement)
		} else if !l.generic && !slices.Contains(l.allowed, m.requirement) {
			_, err = tx.Exec(ctx, `UPDATE partner_applications SET allowed_items=array_append(allowed_items,$2) WHERE application_id=$1`, l.app, m.requirement)
		}
		if err != nil {
			return err
		}
		if err = route(ctx, tx, l.app, t); err != nil {
			return err
		}
		v = t.public(l)
		_, err = tx.Exec(ctx, `INSERT INTO idempotency_keys(actor_id,route,idempotency_key,request_hash,response_status,response_body,expires_at) VALUES($1,$2,$3,$4,200,$5,now()+interval '24 hours')`, p.UserID, routeID, m.key, digest[:], v)
		return err
	})
	if err != nil {
		fail(w, r, err)
		return
	}
	if m.agency {
		result(w, agentTask(v))
	} else {
		result(w, v)
	}
}

func (s *Service) answer(ctx context.Context, tx pgx.Tx, l linked, t task, p model.Principal, u upload) error {
	if t.bankRequest != nil && t.item.Kind == api.FIELD {
		return s.answerStandardField(ctx, tx, l, t, u)
	}
	msg := &pb.CollectionAnswered{ApplicationId: l.app.String(), RequirementId: t.item.RequirementId, RequestRevision: t.rev}
	if t.item.Kind == "FIELD" {
		if u.text == nil || t.item.FieldPath == nil || *t.item.FieldPath != "form.purpose_description" {
			return invalidItem
		}
		if len([]rune(*u.text)) > 1000 {
			return invalidItem
		}
		msg.Answer = &pb.CollectionAnswered_Text{Text: *u.text}
		if _, err := tx.Exec(ctx, `UPDATE applications SET purpose_description=$2,version=version+1,updated_at=greatest(now(),updated_at) WHERE id=$1`, l.app, *u.text); err != nil {
			return err
		}
	} else {
		if u.text != nil || t.item.DocumentType == nil {
			return invalidItem
		}
		digest := sha256.Sum256(u.data)
		size := int64(len(u.data))
		mime := "application/pdf"
		d := common.DocumentMetadata{Id: uuid.New(), DocumentType: *t.item.DocumentType, FileName: u.name, SizeBytes: &size, ContentType: &mime, Sha256: hex.EncodeToString(digest[:]), UploadedAt: time.Now().UTC(), IsMock: true, RequirementId: &t.item.RequirementId, CoveragePeriod: t.item.Period}
		if u.object == "" {
			return conflict
		}
		if err := s.attach(ctx, tx, l.app, p.UserID, d, u.object, &t.item.RequirementId, &t.rev); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE applications SET version=version+1,updated_at=greatest(now(),updated_at) WHERE id=$1`, l.app); err != nil {
			return err
		}
		msg.Answer = &pb.CollectionAnswered_Document{Document: documentProto(d)}
	}
	if t.bankRequest != nil {
		return nil
	}
	return partnerstream.Enqueue(ctx, tx, intakeClient, &pb.PartnerEvent{AggregateId: l.app.String(), Payload: &pb.PartnerEvent_CollectionAnswered{CollectionAnswered: msg}})
}

// Stage the PDF without holding a connection during object storage I/O.
// The final write checks the live assignment and item consent again.
func (s *Service) stageCollectionAnswer(ctx context.Context, m *mutation, p model.Principal, member uuid.UUID, expected int64) error {
	if m.upload.data == nil {
		return nil
	}
	var owner uuid.UUID
	err := pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		l, t, err := m.authorize(ctx, tx, p, member, s)
		if err != nil {
			return err
		}
		if t.version == expected && !t.answered && t.item.Kind == api.DOCUMENT {
			owner = l.app
		}
		return nil
	})
	if err != nil || owner == uuid.Nil {
		return err
	}
	digest := sha256.Sum256(m.upload.data)
	m.upload.object, err = s.stage(ctx, owner, common.DocumentMetadata{Sha256: hex.EncodeToString(digest[:])}, m.upload.data)
	return err
}

func (s *Service) applyCollectionMutation(ctx context.Context, tx pgx.Tx, l linked, t *task, p model.Principal, m mutation) error {
	var err error
	if m.access != nil {
		switch m.access.Recipient {
		case api.CollectionAccessRecipientASSIGNEDAGENT:
			if t.answered || l.agent == nil || slices.Contains(l.direct, m.requirement) {
				return invalidItem
			}
			t.delegated = l.agent
		case api.CollectionAccessRecipientBORROWERDIRECT:
			t.delegated = nil
		}
	} else {
		if t.answered {
			return conflict
		}
		if !m.agency {
			t.delegated = nil
		}
		if err = s.answer(ctx, tx, l, *t, p, m.upload); err != nil {
			return err
		}
		t.answered = true
	}
	if t.delegated == nil && (m.access != nil || m.upload.data != nil || m.upload.text != nil) {
		if _, err = tx.Exec(ctx, `UPDATE partner_collection_tasks SET privacy_revoked=true WHERE application_id=$1 AND requirement_id=$2`, l.app, m.requirement); err != nil {
			return err
		}
	}

	return nil
}
