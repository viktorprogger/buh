# ADR 026: Role-owned personal settings and password change

## Context

Both authenticated roles need self-service password change. The existing application separates accountant and entrepreneur routes (`/a/` and `/e/`), uses different repositories, and already has different responsive navigation shells. There is no browser password-change flow. The feature must preserve role isolation, localized UI, bcrypt password storage, existing sessions, and old database data without a schema migration.

## Alternatives considered

1. Add one shared root personal route and branch on the session role.
   - Fewer route declarations.
   - Makes authorization and shell/repository ownership conditional in one handler and obscures the role-specific URL contract.
2. Add role-owned `/a/personal` and `/e/personal` routes with one shared credential policy.
   - Keeps route ownership and authorization explicit while preventing password rules from drifting.
   - Adds two small route declarations but no duplicated credential policy.

For the accountant mobile navigation:

1. Use a native/Tailwind disclosure menu in the existing header.
   - Matches the requested interaction, requires little state, and avoids adding an overlay lifecycle.
2. Reuse the entrepreneur off-canvas drawer.
   - Provides richer drawer behavior but adds unnecessary interaction machinery and couples the two shells.

## Decision

Choose role-owned `/a/personal` and `/e/personal` routes with a shared credential-change policy, and use a native/Tailwind disclosure menu for accountant mobile navigation. The entrepreneur retains its existing off-canvas sidebar and receives the personal-settings entry.

The flow requires the current password, an eight-character minimum new password, and matching confirmation. It reuses the existing bcrypt repository methods, retains the authenticated session on success, and fails without updating the stored hash when validation, verification, hashing, or persistence fails.

## Consequences

- Role boundaries remain visible in URLs, handlers, templates, and tests.
- Validation rules have one shared owner while repository persistence remains role-specific.
- Accountant mobile navigation becomes a compact, keyboard-usable disclosure without changing desktop meaning.
- No database migration is required.
- Future personal settings can grow under the two role-owned `/personal` pages without restoring the removed accountant settings route.
