# Async authentication status responses

## Context

Protected middleware previously redirected every authentication failure to `/login`. A fetch that received that HTML response could treat it as a successful download payload. Ordinary browser navigation must keep its existing redirect behavior, while asynchronous clients need a status that they can handle without receiving login HTML.

## Alternatives considered

1. **Keep redirects for all requests.** This preserves browser behavior but exposes login HTML to fetch and HTMX clients.
2. **Return 401/403 for every protected request.** This is explicit for APIs but breaks ordinary browser navigation.
3. **Return status responses only for explicitly marked async requests.** This preserves navigation and gives async clients a reliable auth contract.

## Chosen option

Recognize `X-Requested-With: XMLHttpRequest` and `HX-Request: true` as asynchronous requests. Return `401 Unauthorized` for missing or invalid sessions and `403 Forbidden` for valid sessions with the wrong user type. Keep redirecting ordinary requests to `/login`.

The accountant bulk-download fetch marks itself with `X-Requested-With`. On `401`, the frontend navigates immediately to `/login`; it does not add special handling for `403`.

## Consequences

- Expired sessions cannot be mistaken for ZIP responses by the bulk-download client.
- HTMX and other explicitly marked protected requests receive status responses rather than login HTML.
- Browser navigation retains the existing login redirect.
- A frontend `403` remains an error without forced navigation.
