# Changelog

## v0.5.0

- Requires Core `^0.9.0` (security ports, ADR-23 step 14).
- `syncproof` authorizes through Core's `security.Permissions` port instead of
  the removed `contracts.PermissionChecker`. The authenticated tenant and actor
  are placed in the kernel scope (`scope.WithTenant`, `scope.WithActor`) and
  `Allows(ctx, permission)` reads them from there.
- The synthetic notes fixture requires the `security.identity` and
  `security.permissions` capabilities instead of the removed
  `security.current_identity` and `security.permission_checker`.
- Single-tenant mode comes from `tenancy.Tenants.Single(ctx)` (ADR-23 R60.1,
  step 15) instead of the `tenancy.organisation_mode`,
  `tenancy.default_organisation_id` and `tenancy.landlord_domains` settings
  and the removed `contracts.TenantDirectory`. The backend opens only when
  `Single` reports one tenant; an error of `Single` fails the start-up or the
  request that asked and is never read as several tenants. The tenant must be
  active (`Find`) and the mapped host must resolve to it (`Resolve`), so an
  installation host or another tenant's host is refused. The `tenant` setting
  is an optional pin that must name that tenant. `OriginOptions` loses
  `TenancyPresent`, `OrganisationMode`, `DefaultTenantID`, `LandlordHosts`
  and `Directory` and gains `Tenants`.
- `module.json` requires `tenancy.tenants ^1` (core provides it by default).
- `syncproof`'s server reads and writes its tenant rows through core
  `database.Scoped` (ADR-23 R47): `OpenServer` installs its SQLite store as
  the in-process application's store (one server per process,
  `ErrServerOpen`).
