# Data flow and trust boundaries

A Windows Cloud Files placeholder carries identity and metadata. Its presence in Explorer does not guarantee offline bytes. Before working offline, check that the desired content has already been fetched. Never remove a queue or recovery directory to clear an error.

| Package | Responsibility | Review first |
| --- | --- | --- |
| `cmd/clouddrive` | Command dispatch, login and platform gate | [main.go](../cmd/clouddrive/main.go) |
| `auth` | OAuth, saved session and account binding | [OAuth](../auth/google.go), [DPAPI storage](../auth/store_windows.go) |
| `drive` | Metadata, change cursor, binary content, quota and mutations | [Index](../drive/namespace_index.go), [cache](../drive/cache.go) |
| `journal` | Immutable bytes and ordered manifests | [Queue](../journal/journal.go) |
| `monitor` | Change notifications and recovery scanning | [Monitor](../monitor/monitor_windows.go) |
| `syncengine` | Pending jobs, conflicts and acknowledgements | [Engine](../syncengine/engine_windows.go) |
| `wincloud` | Native mount, projection, tray and recovery | [Projection](../wincloud/dynamic_projection_windows.go), [deletion](../wincloud/personal_delete_windows.go) |

## Reading and writing

1. A metadata feed identifies remote objects by ID. The catalog validates parentage, depth, names, aliases and version information before projection. A missing item in a feed does not authorize removal of local bytes.
2. A read may hydrate content. Cache entries must match expected length and the supplied digest. Catalog metadata and user edits live separately.
3. A local save needs a durable snapshot or a pending local intent. The personal projection has its own [intent path](../wincloud/projection_writer_windows.go). The generic sync engine uses a [journal](../journal/journal.go). Recovery must preserve both.
4. On uncertain completion, reconcile by remote identity and content before retrying. [Large updates](../wincloud/projection_transfer_windows.go) may create a separate conflict copy if an atomic replacement cannot be established. A failed or unacknowledged job must survive restart.
5. An eligible folder deletion requires a durable receipt before approval. Check both the local folder and the remote identity, including the exact transaction. An ordinary binary delete must fail closed. The current OS limitation is tracked in [validation](validation.md#delete-safety).

## Google access

The public dev.61 viewer uses only Drive metadata read access and a separate DPAPI store. It can only request the account overview and file listings. The local sample and the Google viewer are independent. See [viewer setup and privacy](viewer.md).

### Developer client only

Build and local tests require no Google account. For future integration tests use a separate Windows user and a disposable Google account with only synthetic files. Prepare a Google Cloud project with the Drive API enabled, configure a consent screen with a test user and create a Desktop OAuth client. Keep the downloaded client JSON outside the repository. Interactive preview setup can select the existing JSON. Never commit or distribute it.

The client requests the full `https://www.googleapis.com/auth/drive` scope. This allows broad access, including writes, across the authorized account. The current design enumerates existing My Drive contents. Reducing scope would require rethinking how those files are discovered. Public OAuth verification remains open.

The browser flow uses PKCE, a random state and a loopback callback. Windows DPAPI protects saved sessions in the current user's context. A new machine needs its own authorization. Cached documents, snapshots, metadata, local error messages and recovery receipts can contain private data. Treat the entire Windows profile and backups as sensitive. Signing in may register background startup. The installed app can also create an Explorer drive alias, shortcuts and shell entries.

## Operational boundaries

- Run one owner per queue. Process-local locking does not order independent processes.
- Do not mount over an unrelated drive letter. Verify enrollment and volume identity before changing a mapping.
- Recover an original with an atomic same-volume move only after the copy and receipt are verified. Cross-volume failure must leave the original in place.
- Do not enable recursive delete, second-account writes or unrestricted installation before their acceptance checks pass.
