package server

import (
	"maps"
	"net/http"
	"slices"

	"github.com/mahauber/agentgateway-portal/internal/identity"
)

const unknownRoute = "/api/"

var readRoutes = map[string][]identity.Role{
	"GET /api/v1/alerts":          {identity.Reader},
	"GET /api/v1/audit":           {identity.Reader},
	"GET /api/v1/audit.csv":       {identity.Reader},
	"GET /api/v1/budget-requests": {identity.Reader},
	"GET /api/v1/budgets":         {identity.Reader, identity.CostReader},
	"GET /api/v1/calls":           {identity.Reader},
	"GET /api/v1/costs/summary":   {identity.Reader, identity.CostReader},
	"GET /api/v1/erasures":        {identity.Reader},
	"GET /api/v1/focus":           {identity.Reader, identity.CostReader},
	"GET /api/v1/focus/preview":   {identity.Reader, identity.CostReader},
	"GET /api/v1/gateway":         {identity.Reader},
	"GET /api/v1/gateways":        {identity.Reader, identity.CostReader},
	"GET /api/v1/keys":            {identity.Reader},
	"GET /api/v1/keys/{name}":     {identity.Reader},
	"GET /api/v1/models":          {identity.Reader},
	"GET /api/v1/models/overview": {identity.Reader},
	"GET /api/v1/usage":           {identity.Reader},
	"GET /api/v1/usage.csv":       {identity.Reader},
}

var personalRoutes = []string{
	"GET /api/v1/me",
	"GET /api/v1/me/budget-requests",
	"GET /api/v1/me/export",
	"GET /api/v1/me/keys",
	"GET /api/v1/me/usage",
	"PATCH /api/v1/me/keys/{name}",
	"POST /api/v1/me/budget-requests",
	"POST /api/v1/me/keys/{name}/revoke",
	"POST /api/v1/me/keys/{name}/revoke-previous",
	"POST /api/v1/me/keys/{name}/rotate",
}

// ListedRoutes returns the patterns of the routes under /api/v1 that Handler's access table names,
// each list sorted: read holds the routes open to roles beside admin, personal those open to every
// signed-in person. Any other route is for admins only.
func ListedRoutes() (read, personal []string) {
	return slices.Sorted(maps.Keys(readRoutes)), slices.Sorted(slices.Values(personalRoutes))
}

func mayCall(a identity.Actor, route string) bool {
	return a.Admin || slices.Contains(personalRoutes, route) || a.HoldsAny(readRoutes[route])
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
			writeError(w, http.StatusForbidden, "forbidden", "Your roles do not allow this.")
		default:
			api.ServeHTTP(w, r)
		}
	})
}
