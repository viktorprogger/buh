# Durable lessons

- For accountant paušal copy, migrations and business code are separate boundaries: assume the deployed schema, validate request and selected-row business integrity, and rely on normal SQL plus PostgreSQL constraints/transactions. Do not inspect migration markers/catalogs or reconstruct schema constraints at runtime.
- Bulk preflight diagnostics may continue after recoverable business findings, but must stop on fatal SQL, connection, cancellation, or input-limit failures. Preserve prior findings and native causes, mark validation incomplete, and never query an aborted transaction or approve a partial plan.
- Self-service credential changes should remain role-owned and separate from business-profile routes, while sharing validation and preserving the authenticated session after a successful hash update.
