package httpapi

import (
	"context"
	"net/http"

	"workgraph.local/platform/internal/access"
	"workgraph.local/platform/internal/directory/domain"
	"workgraph.local/platform/internal/jsonwire"
)

type GroupsService interface {
	Groups(context.Context, access.Principal, string) ([]domain.ParticipantGroup, error)
	GroupMembers(context.Context, access.Principal, string, string) ([]domain.GroupParticipant, error)
	ChangeGroup(context.Context, access.Principal, string, domain.GroupChange) (string, error)
}

type groupName struct {
	Name string `json:"name"`
}

type groupRole struct {
	Role string `json:"role"`
}

type groupMember struct {
	Account string `json:"account"`
	Role    string `json:"role"`
}

func groupMutation[T any](c Config, readBody bool, change func(T) domain.GroupChange, status int) http.HandlerFunc {
	return directoryAuthorized(c, func(w http.ResponseWriter, r *http.Request, p access.Principal) {
		if r.URL.RawQuery != "" {
			directoryError(w, domain.ErrInvalid)
			return
		}
		var body T
		if readBody {
			raw, ok := forgeBody(w, r, 4096)
			if !ok {
				return
			}
			if jsonwire.DecodeObject(raw, &body) != nil {
				writeError(w, 400, "invalid_request", "Некорректные данные группы")
				return
			}
		}
		input := change(body)
		input.GroupID, input.UserID = r.PathValue("group"), r.PathValue("user")
		groupID, err := c.Groups.ChangeGroup(r.Context(), p, r.PathValue("project"), input)
		if err != nil {
			directoryError(w, err)
			return
		}
		if status == http.StatusNoContent {
			w.WriteHeader(status)
			return
		}
		writeJSON(w, status, map[string]string{"id": groupID})
	})
}

func registerGroups(mux *http.ServeMux, c Config) {
	if c.Groups == nil {
		return
	}
	const path = "/v1/projects/{project}/groups"
	mux.HandleFunc("GET "+path, directoryView(c, false, func(ctx context.Context, p access.Principal, r *http.Request) ([]domain.ParticipantGroup, error) {
		return c.Groups.Groups(ctx, p, r.PathValue("project"))
	}))
	mux.HandleFunc("GET "+path+"/{group}/members", directoryView(c, false, func(ctx context.Context, p access.Principal, r *http.Request) ([]domain.GroupParticipant, error) {
		return c.Groups.GroupMembers(ctx, p, r.PathValue("project"), r.PathValue("group"))
	}))
	mux.HandleFunc("POST "+path, groupMutation(c, true, func(b groupName) domain.GroupChange {
		return domain.GroupChange{Action: "create", Name: b.Name}
	}, 201))
	mux.HandleFunc("PATCH "+path+"/{group}", groupMutation(c, true, func(b groupName) domain.GroupChange {
		return domain.GroupChange{Action: "rename", Name: b.Name}
	}, 200))
	mux.HandleFunc("PUT "+path+"/{group}", groupMutation(c, true, func(b groupRole) domain.GroupChange {
		return domain.GroupChange{Action: "attach", Role: b.Role}
	}, 200))
	mux.HandleFunc("PUT "+path+"/{group}/members", groupMutation(c, true, func(b groupMember) domain.GroupChange {
		return domain.GroupChange{Action: "set_member", Account: b.Account, Role: b.Role}
	}, 200))
	for suffix, action := range map[string]string{"/{group}": "detach", "/{group}/definition": "delete", "/{group}/members/{user}": "remove_member"} {
		mux.HandleFunc("DELETE "+path+suffix, groupMutation(c, false, func(_ struct{}) domain.GroupChange {
			return domain.GroupChange{Action: action}
		}, 204))
	}
}
