# Diagrams

## `platform-wiring.html`

Five figures of the platform as deployed on 2026-09-01. Self-contained: hand-authored
inline SVG, no build step, no JavaScript, no external assets beyond a Google Fonts
stylesheet. Open it directly in a browser, or view the published version linked in
the pull request.

| figure | claim it makes |
|---|---|
| 1 · What runs where | Five namespaces, one Postgres, one realm. The kagent controller serves the management API, A2A and `/mcp` from a **single** listener on `:8083` — which is why figure 5's control has to inspect paths. |
| 2 · How a request gets in | No LoadBalancer and no Ingress. Three port-forwards into one shared Gateway; teams own their own `HTTPRoute`s. The local port numbers are load-bearing. |
| 3 · Auth flow, browser | oauth2-proxy runs the OIDC code flow. Steps 3 and 6 reach the same Keycloak by two different addresses, which is why OIDC discovery is disabled. |
| 4 · Auth flow, API | Key distribution is drawn as its own phase: **the gateway's control plane fetches JWKS, not the proxy.** Bob authenticates and is still refused — 403 at the gateway. |
| 5 · The path no gateway can see | North–south vs east–west. An agent pod calling `KAGENT_URL` never traverses the gateway, so the L7 network policy is not redundant with it. |

The figures are theme-aware — every colour comes from a token defined for light,
dark, and the un-stamped system default, so they render correctly on either ground.

**Keep them honest.** These describe the cluster as configured. Figure 4 is verified
end to end; figure 3's interactive browser login has not been driven by a human yet.
If the wiring changes, change the figure or delete it — a stale architecture diagram
is worse than none.
