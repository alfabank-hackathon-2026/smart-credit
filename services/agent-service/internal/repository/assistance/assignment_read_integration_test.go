package assistancerepository_test

import (
	"errors"
	"sort"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/alfabank-hackathon-2026/smart-credit/services/agent-service/internal/domain"
	"github.com/alfabank-hackathon-2026/smart-credit/services/agent-service/internal/model"
	assignmentrepository "github.com/alfabank-hackathon-2026/smart-credit/services/agent-service/internal/repository/assignment"
	"github.com/alfabank-hackathon-2026/smart-credit/services/agent-service/internal/usecase/assignment/read"
)

func readAssignmentFixture(t *testing.T, db *pgxpool.Pool, agentID uuid.UUID, slot int, offeredAt time.Time) uuid.UUID {
	t.Helper()
	event := queuedRequest(t, db)
	id := uuid.New()
	exec(t, db, "INSERT INTO agent_slots (agent_id, slot_no) VALUES ($1,$2)", agentID, slot)
	err := assignmentrepository.New(db).SaveOffered(t.Context(), domain.Assignment{
		ID: id, AssistanceID: event.Snapshot.ID, RequestID: event.Snapshot.RequestID,
		OrgID: event.Snapshot.OrgID, Scope: event.Snapshot.Scope, RequestVersion: event.Snapshot.RequestVersion,
		AgentID: agentID, Version: 1, Status: "OFFERED", OfferedAt: offeredAt, ExpiresAt: offeredAt.Add(time.Minute),
	}, slot)
	if err != nil {
		t.Fatal(err)
	}

	return id
}

func TestAssignmentReadOwnershipPaginationAndAccessIntegration(t *testing.T) {
	db := database(t)
	agentID, otherAgentID := availableAgent(t, db), availableAgent(t, db)
	now := time.Now().UTC().Add(-time.Minute).Truncate(time.Microsecond)
	ids := make([]uuid.UUID, 0, 4)
	ids = append(ids,
		readAssignmentFixture(t, db, agentID, 1, now),
		readAssignmentFixture(t, db, agentID, 2, now),
		readAssignmentFixture(t, db, agentID, 3, now),
	)
	sort.Slice(ids, func(i, j int) bool { return ids[i].String() < ids[j].String() })
	ids = append(ids, readAssignmentFixture(t, db, agentID, 4, now.Add(time.Second)))

	foreignID := readAssignmentFixture(t, db, otherAgentID, 1, now)
	repo := assignmentrepository.New(db)
	uc := read.New(repo, nil, time.Second)
	limit := 1
	input := read.Input{AgentID: agentID, Limit: &limit, Status: "OFFERED"}
	for index, wantID := range ids {
		page, err := uc.List(t.Context(), input)
		if err != nil || len(page.Items) != 1 || page.Items[0].ID != wantID {
			t.Fatalf("page %d=%+v err=%v", index, page, err)
		}

		if index < len(ids)-1 && page.NextCursor == nil || index == len(ids)-1 && page.NextCursor != nil {
			t.Fatalf("page %d cursor=%v", index, page.NextCursor)
		}

		input.Cursor = page.NextCursor
	}

	for _, id := range []uuid.UUID{foreignID, uuid.New()} {
		if _, err := uc.Get(t.Context(), agentID, id); !errors.Is(err, domain.ErrAssignmentNotFound) {
			t.Fatalf("foreign/missing id=%s err=%v", id, err)
		}
	}

	item, err := uc.Get(t.Context(), agentID, ids[0])
	if err != nil || item.ID != ids[0] || item.AgentID != agentID || item.GrantID != nil || item.Reason != "" {
		t.Fatalf("item=%+v err=%v", item, err)
	}

	assignments, err := repo.List(t.Context(), model.AssignmentFilter{AgentID: otherAgentID, Limit: 20})
	if err != nil || len(assignments) != 1 || assignments[0].ID != foreignID {
		t.Fatalf("other agent assignments=%+v err=%v", assignments, err)
	}
}

func TestAssignmentReadStatesIntegration(t *testing.T) {
	db := database(t)
	agentID := availableAgent(t, db)
	now := time.Now().UTC().Add(-time.Minute).Truncate(time.Microsecond)
	ids := []uuid.UUID{readAssignmentFixture(t, db, agentID, 1, now)}
	readAssignmentFixture(t, db, agentID, 2, now)
	readAssignmentFixture(t, db, agentID, 3, now)
	readAssignmentFixture(t, db, agentID, 4, now)
	uc := read.New(assignmentrepository.New(db), nil, time.Second)
	var item domain.Assignment
	var err error

	exec(t, db, "UPDATE assignments SET status='PENDING_ACTIVATION', version=2 WHERE id=$1", ids[0])
	item, err = uc.Get(t.Context(), agentID, ids[0])
	if err != nil || item.Status != "PENDING_ACTIVATION" || item.Version != 2 {
		t.Fatalf("pending item=%+v err=%v", item, err)
	}

	exec(t, db, "UPDATE assignments SET status='ACTIVE', grant_id=$2, grant_version=1, version=3 WHERE id=$1", ids[0], uuid.New())
	if _, err := uc.Get(t.Context(), agentID, ids[0]); !errors.Is(err, domain.ErrAssignmentAccessUnavailable) {
		t.Fatalf("ACTIVE without check: %v", err)
	}

	page, err := uc.List(t.Context(), read.Input{AgentID: agentID})
	if !errors.Is(err, domain.ErrAssignmentAccessUnavailable) || len(page.Items) != 0 {
		t.Fatalf("ACTIVE page=%+v err=%v", page, err)
	}

	page, err = uc.List(t.Context(), read.Input{AgentID: agentID, Status: "OFFERED"})
	if err != nil || len(page.Items) != 3 {
		t.Fatalf("status filter page=%+v err=%v", page, err)
	}

	exec(t, db, "UPDATE assignments SET status='CLOSED', slot_no=NULL, reason='CLIENT_CANCELLED', version=4 WHERE id=$1", ids[0])
	item, err = uc.Get(t.Context(), agentID, ids[0])
	if err != nil || item.Status != "CLOSED" || item.Reason != "CLIENT_CANCELLED" || item.Version != 4 {
		t.Fatalf("closed item=%+v err=%v", item, err)
	}
}
