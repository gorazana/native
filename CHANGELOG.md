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
