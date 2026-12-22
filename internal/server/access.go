package server

import (
	"maps"
	"net/http"
	"slices"

	"github.com/mahauber/agentgateway-portal/internal/identity"
)

const unknownRoute = "/api/"

type audience func(identity.Actor) bool

func admins(a identity.Actor) bool { return a.Admin }

var readRoutes = map[string]audience{
	"GET /api/v1/alerts":          admins,
	"GET /api/v1/audit":           admins,
	"GET /api/v1/audit.csv":       admins,
	"GET /api/v1/budget-requests": admins,
	"GET /api/v1/budgets":         admins,
	"GET /api/v1/calls":           admins,
	"GET /api/v1/costs/summary":   admins,
	"GET /api/v1/focus":           admins,
	"GET /api/v1/focus/preview":   admins,
	"GET /api/v1/gateway":         admins,
	"GET /api/v1/gateways":        admins,
	"GET /api/v1/keys":            admins,
	"GET /api/v1/keys/{name}":     admins,
	"GET /api/v1/models":          admins,
	"GET /api/v1/usage":           admins,
	"GET /api/v1/usage.csv":       admins,
}

var personalRoutes = []string{
	"GET /api/v1/me",
	"GET /api/v1/me/budget-requests",
	"GET /api/v1/me/keys",
	"GET /api/v1/me/usage",
	"PATCH /api/v1/me/keys/{name}",
	"POST /api/v1/me/budget-requests",
	"POST /api/v1/me/keys/{name}/revoke",
	"POST /api/v1/me/keys/{name}/revoke-previous",
	"POST /api/v1/me/keys/{name}/rotate",
}

// ListedRoutes returns the patterns of the routes under /api/v1 that Handler's access table names,
// each list sorted: read holds the routes with an audience of their own, personal those open to
// every signed-in person. Any other route is for admins only.
func ListedRoutes() (read, personal []string) {
	return slices.Sorted(maps.Keys(readRoutes)), slices.Sorted(slices.Values(personalRoutes))
}

func mayCall(a identity.Actor, route string) bool {
	if a.Admin || slices.Contains(personalRoutes, route) {
		return true
	}

	included, ok := readRoutes[route]

	return ok && included(a)
}

func access(api *http.ServeMux) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, route := api.Handler(r)
		r.Pattern = route
		actor, ok := identity.ActorFrom(r.Context())

		switch {
		case route == unknownRoute:
			api.ServeHTTP(w, r)
		case !ok || actor.Name == "":
			writeError(w, http.StatusUnauthorized, "unauthenticated", "Sign in first.")
		case !mayCall(actor, route):
			writeError(w, http.StatusForbidden, "forbidden", "Only admins may do this.")
		default:
			api.ServeHTTP(w, r)
		}
	})
}
