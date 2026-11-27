package scim

import (
	"net/http"
	"testing"
)

// invitedInGroups creates an invite for a@old.example in the groups Staff and
// Other, as SCIM provisioning would, and returns its id and the group ids.
func invitedInGroups(t *testing.T, fc *fakeClient) (userID string, groupIDs []string) {
	t.Helper()
	u, _ := fc.InviteUser(t.Context(), "a@old.example", "A Person", roleMember)
	for _, name := range []string{"Staff", "Other"} {
		g, _ := fc.CreateGroup(t.Context(), name, "ext-"+name)
		_ = fc.AddUserToGroup(t.Context(), g.ID, u.ID)
		groupIDs = append(groupIDs, g.ID)
	}
	return u.ID, groupIDs
}

const putNewEmail = `{"userName":"a","externalId":"kc-a","name":{"givenName":"A","familyName":"Person"},
	"emails":[{"value":"a@new.example","primary":true}],"active":true}`

func TestEmailChangeOfInviteRejectedByDefault(t *testing.T) {
	s, fc := testServer()
	id, _ := invitedInGroups(t, fc)

	rec := do(t, s.Handler(), "PUT", "/scim/v2/Users/"+id, putNewEmail)
	if rec.Code != http.StatusConflict {
		t.Fatalf("PUT: %d %s, want 409", rec.Code, rec.Body)
	}
	if fc.users[id].Email != "a@old.example" || len(fc.users) != 1 {
		t.Fatal("rejected PUT changed the account")
	}
}

func TestEmailChangeRecreatesInvite(t *testing.T) {
	s, fc, store := testServerWithExternalIDs(t, false)
	s.WithRecreateOnEmailChange(true)
	oldID, groups := invitedInGroups(t, fc)
	_ = store.Set(oldID, "kc-a")
	h := s.Handler()

	// The old id is gone: 404 makes the client look the user up again.
	if rec := do(t, h, "PUT", "/scim/v2/Users/"+oldID, putNewEmail); rec.Code != http.StatusNotFound {
		t.Fatalf("PUT: %d %s, want 404", rec.Code, rec.Body)
	}
	if _, ok := fc.users[oldID]; ok {
		t.Fatal("old invite still exists")
	}
	newID, ok := store.Lookup("kc-a")
	if !ok || newID == oldID {
		t.Fatalf("externalId kc-a resolves to %q, want the new invite", newID)
	}
	nu := fc.users[newID]
	if nu.Email != "a@new.example" || nu.Role != roleMember {
		t.Fatalf("new invite: email=%s role=%s", nu.Email, nu.Role)
	}
	for _, g := range groups {
		if !fc.members[g][newID] {
			t.Fatalf("new invite is not in group %s", fc.groups[g].Name)
		}
	}

	// Keycloak's plugin then creates the user, which adopts the new invite.
	rec := do(t, h, "POST", "/scim/v2/Users", putNewEmail)
	var u User
	decode(t, rec, &u)
	if rec.Code != http.StatusCreated || u.ID != newID {
		t.Fatalf("POST: %d id=%s, want 201 with %s", rec.Code, u.ID, newID)
	}
}

func TestEmailChangeRecreateKeepsSuspension(t *testing.T) {
	s, fc := testServer()
	s.WithRecreateOnEmailChange(true)
	oldID, _ := invitedInGroups(t, fc)
	fc.users[oldID].IsSuspended = true

	body := `{"userName":"a","emails":[{"value":"a@new.example","primary":true}],"active":false}`
	if rec := do(t, s.Handler(), "PUT", "/scim/v2/Users/"+oldID, body); rec.Code != http.StatusNotFound {
		t.Fatalf("PUT: %d %s, want 404", rec.Code, rec.Body)
	}
	u, _ := fc.FindUserByEmail(t.Context(), "a@new.example")
	if u == nil || !u.IsSuspended {
		t.Fatalf("new invite = %+v, want suspended", u)
	}
}

func TestEmailChangeToTakenAddressConflicts(t *testing.T) {
	s, fc := testServer()
	s.WithRecreateOnEmailChange(true)
	oldID, _ := invitedInGroups(t, fc)
	_, _ = fc.InviteUser(t.Context(), "a@new.example", "Someone", roleViewer)

	if rec := do(t, s.Handler(), "PUT", "/scim/v2/Users/"+oldID, putNewEmail); rec.Code != http.StatusConflict {
		t.Fatalf("PUT: %d %s, want 409", rec.Code, rec.Body)
	}
	if _, ok := fc.users[oldID]; !ok || len(fc.users) != 2 {
		t.Fatal("conflicting PUT changed the accounts")
	}
}

// A signed-in user is found by the OIDC sub at the next login, and Outline
// takes the new address then. The PUT succeeds and the account stays.
func TestEmailChangeOfSignedInUserIsLeftToOutline(t *testing.T) {
	for _, recreate := range []bool{false, true} {
		s, fc := testServer()
		s.WithRecreateOnEmailChange(recreate)
		id, groups := invitedInGroups(t, fc)
		active := "2026-11-27T20:00:00Z"
		fc.users[id].LastActiveAt = &active

		rec := do(t, s.Handler(), "PUT", "/scim/v2/Users/"+id, putNewEmail)
		var u User
		decode(t, rec, &u)
		if rec.Code != http.StatusOK || u.ID != id || u.UserName != "a@old.example" {
			t.Fatalf("recreate=%v: %d id=%s userName=%s", recreate, rec.Code, u.ID, u.UserName)
		}
		if len(fc.users) != 1 || !fc.members[groups[0]][id] {
			t.Fatalf("recreate=%v: signed-in user lost its account or group", recreate)
		}
	}
}

func TestSameEmailOtherCaseIsNoChange(t *testing.T) {
	s, fc := testServer()
	id, _ := invitedInGroups(t, fc)
	rec := do(t, s.Handler(), "PUT", "/scim/v2/Users/"+id,
		`{"userName":"a","emails":[{"value":"A@Old.Example","primary":true}],"active":true}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("PUT: %d %s, want 200", rec.Code, rec.Body)
	}
}
