# Wire facts

Behaviour established by probing the live API, per package. Everything here
disagrees with — or is absent from — the published specs, which is why it is
written down: the spec is not the authority, the gateway and the server are.

The standard for anything in this file: a probe against a live tenant with a
**known-good control in the same invocation**. A bare 401 or 403 proves nothing
on its own (see [Diagnosing a refusal](#diagnosing-a-refusal)), and a single
probe of a routing question is not evidence — the unrouted tell is a *repeated*
`403 BAD_PERMISSIONS`.

Rules derived from this file live in [CLAUDE.md](../CLAUDE.md); this is the
evidence behind them.

---

## Diagnosing a refusal

Four layers can refuse a request and three of them look alike. The response
*body formatting* separates them:

| probe | status | body | layer |
|---|---|---|---|
| `not-a-namespace/v1/…` | 404 | `404 page not found`, plain text | gateway, unknown namespace |
| `pro/v2/…/no-such-endpoint` | 403 | compact JSON, `BAD_PERMISSIONS`, top-level `traceId` | authorization service, no rule for the path |
| `pro/v1/…/buildings/nonsense` | 400 | pretty-printed (`"code" : "INVALID_ID"`) | reached Jamf Pro |
| anything, ~30 ms, HTML | 403 | CloudFront page, `x-cache: Error from cloudfront`, `x-amz-cf-id`, **no Jamf `traceId`** | edge WAF |

Jamf Pro pretty-prints its JSON; the gateway emits compact JSON. So a compact
`BAD_PERMISSIONS` means the request never reached Pro and no scope grant will fix
it. An edge block carries no Jamf `traceId` at all, so there is nothing in Jamf's
logs to correlate and the `x-amz-cf-id` is the only handle for an AWS-side WAF
lookup. Do not encode any of this in the transport — it is a serialiser tell, not
a contract.

**A 403 that varies by credential is a capability grant. A 403 that is constant
across credentials is a missing authorization rule.** Telling them apart needs
two credentials, not two paths. Probed 2026-08-29:

| path | EU tenant | EU environment | US tenant |
|---|---|---|---|
| `GET /pro/v1/api-roles` | 200 | 403 | 200 |
| `GET /pro/v2/smtp-server/allowed-auth-types` | 403 | 200 | 403 |
| `GET /pro/v1/pki/digicert/…/privilege-check` | 403 | 400 `NOT_FOUND` (reached Pro) | 403 |
| `GET /pro/v2/environment-type` | 403 | 403 | 403 |

`environment-type` was the only structurally-refused row, and it has no rule in
the gateway's authorization policy on any branch — which is what made its 403
permanent and assertable. **A retraction worth not repeating:** an earlier pass
dated the deployed policy bundle by arguing that two newly-added rules were
"still refused". They were refused because those *tenant* credentials lacked the
capability; the same paths answered 200 for an environment credential against the
same bundle. Re-probe with a second credential before concluding anything about a
rollout.

**Tokens live 900 seconds, and a rejected token gives the same plain-text
`401 Authentication failed` as a credential with no policy for the api-product.**
Two rounds of scope probing were reported wrongly — once from a cached expired
token, once from a broken shell helper — before a known-good positive control in
the *same* invocation showed the harness, not the API, was at fault.

### A plain-text 401 does not distinguish a bad token from an ungranted api-product (2026-09-11)

Recorded because the SDK now annotates it, and because the annotation is the only
thing separating two causes that need opposite remedies — rotate the secret versus
get the api-product granted.

Probed against `eu.api.jamfcloud.com` with one environment credential
(`<jsc-tenant-b>`), all in one invocation, with 200 controls:

| request | status | content-type | body | `x-tyk-trace-id` |
|---|---|---|---|---|
| `GET /pro/v1/jamf-pro-version`, valid token | 200 | `application/json` | `{"version":"11.31.1-…"}` | yes |
| `GET /pro/v1/pki/certificate-authority/active`, valid token | 200 | `application/json` | real CA subject | yes |
| `GET /pro/v1/jamf-pro-version`, **bogus** token | 401 | `text/plain; charset=utf-8` | `Authentication failed` (22 B) | yes |
| `GET /audit/v1/audit/sources`, **valid** token | 401 | `text/plain; charset=utf-8` | `Authentication failed` (22 B) | yes |
| `GET /securitycloud/v1/categories`, **valid** token | 401 | `text/plain; charset=utf-8` | `Authentication failed` (22 B) | yes |
| `GET /not-a-namespace/v1/thing`, valid token | 404 | `text/plain; charset=utf-8` | `404 page not found` (19 B) | **no** |
| `GET /licensing/v1/licenses`, valid token | 404 | `text/plain; charset=utf-8` | `404 page not found` (19 B) | **no** |

**The ungranted-api-product 401 and the rejected-token 401 are byte-identical**,
both 22 bytes of `text/plain`, both carrying a trace id — so neither the body, the
content type nor the headers separate them. The rows above settle it the way a 403
has to be settled, by varying the credential rather than the path: the *same*
token that answered 200 on two `pro` paths answered 401 on `audit` and
`securitycloud`. Second credential for the other direction: the organization
credential (`<org-a>`, `us.api.jamfcloud.com`) reads `/licensing/v1/licenses` at
200 — 16 licences — and gets a structured `400 REQUEST_CONTEXT_NOT_PROVIDED` on
`/pro/v1/jamf-pro-version`, which is a scope-header fault and a different layer.

`/licensing/v1/licenses` 404s on the EU gateway with no trace id, which is the
unmounted-namespace answer, not a grant answer, and matches `account` being US
only.

**Two of those rows have already moved, and the wording has not.** Re-probed
later the same day on the same environment credential, with the same 200 control:
`/audit/v1/audit/sources` now answers **200** (real sources) and
`/securitycloud/v1/categories` **200** (36 categories), so the *ungranted*
api-product half of the table is no longer reproducible with this credential —
the grant changed under it, which is a reminder that a 401 classified by varying
the credential is dated evidence, not a standing property. What did not move is
the body: a garbage bearer, a bare `Bearer` carrying no token and a `Basic`
scheme all still answer the byte-identical 22-byte `Authentication failed`, and a
*missing* `Authorization` header answers JSON instead —
`{"httpStatus":401,"message":"unauthorized access"}`, `message` rather than
`errors[]`. A bogus path inside a granted namespace answers a structured
`403 BAD_PERMISSIONS`, not a plain-text 401.

So four distinct credential-shaped faults produce one wording, and nothing yet
observed produces a second one. That is the evidence `nonJSONAuthGuidance` keys on
the status alone rather than matching the body — see its godoc for why the two
failure modes are not symmetric.

**Correction to the table above: `x-cache: Error from cloudfront` is not an
edge-block tell.** It appears on the gateway's own plain-text 401 and 404 as
well — CloudFront emits it for any non-2xx it passes through. The reliable edge
tells stay the ones already listed: an HTML body and **no Jamf `traceId`**.

**`x-amz-cf-id` is on every response, 200s included** (`dzzx90b-D0H…` on the
version control above). So it identifies a CloudFront request, not a CloudFront
error, and must only be read as an edge handle once the body has already been
established as an HTML page — which is what `edgeRequestID` does, being reachable
only from `summarizeNonJSONError`.

**A caller cannot check its own grants.** The token endpoint returns an opaque
token (one segment, not a JWT) and the token response's `scope` comes back empty.
With `GET /v1/api-role-privileges` withdrawn at GA there is no introspection path
at all: whether a credential holds a capability is visible only in Jamf Account.

### Where the per-path allowlist lives

Not in the gateway's API definitions. pro, proclassic and securitycloud are all
**catch-all proxies** — one listen path per product, path prefix stripped, no
per-path allowlist, product-level scopes — and no withdrawn path name appears in
them anywhere. The audit globs in the securitycloud definition are *audit* rules,
not routing.

The decision is made by a separate authorization service, and its policies are
**hand-written OPA rego, one policy per namespace, each defaulting to
`allow := false`** — so **a path with no `allow` rule is a 403 by construction**.
Two things about reading it:

- **Policy path arrays begin with `"api"`** even though the GA edge 404s anything
  under `/api`. The edge re-prefixes before the gateway, so those are internal
  paths and must not be used to reason about caller URLs.
- **A merged rule is not a deployed rule.** The policy bundle is tagged from its
  own commit and rolled out separately, and the gateway's API definitions name the
  bundle but never a version. Nothing readable offline gives the deployed digest —
  the wire is the only oracle. As of 2026-08-29 the deployed bundle sat between 18
  and 28 August in both regions, dated from *deletions* (credential-independent),
  not additions.

Where to read the policy itself, and the internal changes cited throughout this
document, is recorded in `docs/local/internal-provenance.local.md`, which is not
tracked.

It is also genuinely independent evidence, unlike `_permissions/routes.yaml`,
which is **generated from the specs' own `x-required-privileges`** and therefore
cannot corroborate them. Proven, not assumed: twelve pro GETs absent from
`routes.yaml` (`/startup-status`, `/v1/dashboard`, `/v1/health-check`, …) all
answer 200, so a missing route entry is not the mechanism behind any 403.

A stale local checkout of either shows old config and looks authoritative. Read
the fetched remote ref, not the working tree.

### The whole registry cross-checked against the allowlist (2026-08-31)

Every generated `Privileges` entry was matched against every `allow` rule in the
gateway's authorization policy — 1483 SDK operations against 1861 rules in 275
non-test policy files, keyed on HTTP method plus path template with the package's
namespace prefixed under `"api"`. **1475 matched a policy route and
1454 of those agree with it exactly**, so the specs' `x-required-privileges` are
corroborated by an oracle that is not derived from them. The 29 that do not
agree, and the 8 with no matching rule, are each one of five things:

- **18 `account` operations: the spec declares nothing and the policy requires a
  capability.** The gateway's account policy gates them on `licensing:read`,
  `deal-registration:read`, `distributor-actions:{create,read,update}`,
  `sso-connections:{c,r,u,d}` and `sso-domains:{c,r,u,d}` — exactly the five
  capabilities the permissions-map article lists under organization scope. The
  published licensing, partners and sso specs carry no `x-required-privileges` at
  all, so the registry reports an empty set and **the SDK is the one
  under-reporting**. Do not hand-supply the names — a local privilege table is
  the same shadowing liability `schemaPatches` is, with nothing to panic when
  upstream fixes it — and do not read an empty `Scoped` slice as "no privilege
  required"; the godoc says so.

  **The cause is a bundle-pipeline coupling, not missing authorship** (traced
  2026-08-31 against the spec source commit v1877 was built from). All 18
  privileges *are* declared upstream, twice: inline in each account spec's own
  source `openapi.yaml` (1 + 7 + 10) and again in each spec's source `config.yaml`
  under `requiredPrivileges.operations`. The build injects
  them into the published artifact only when `betaApiConfig.enabled: true`, and
  the correlation is exact — those three specs are the only ones without that
  block and the only three whose privileges are stripped; all 19 others have it
  and publish theirs intact. The account-sso source config documents the
  consequence in its own comment. The account APIs opt out of `betaApiConfig`
  correctly: it drives the beta `/{scopeType}/{scopeId}` path transform, which
  cannot apply to an organization-scoped API that resolves the org from the
  token. Privilege injection and path-prefix transformation simply share one
  switch.

  So the values are corroborated three ways — source spec, source config, and the
  gateway's account policy, which the config cites by name — and the published
  artifact is the only dissenter. **The upstream ask is to decouple `requiredPrivileges`
  injection from `betaApiConfig`**, not to add the privileges: any future API
  that opts out of the beta transform loses its privilege metadata the same way,
  silently. Re-check this when the account holds are lifted; if the coupling is
  fixed, the 18 empty sets fill in with no SDK change beyond the ingest.
- **3 `/logflush` DELETEs: the policy keeps an alternative the spec dropped.**
  `has_any_of_permissions([…policies:delete, flush-policy-logs:execute])`, so
  either capability still admits the caller. This is the platform's **only**
  cross-capability OR — every other multi-capability route uses
  `has_all_permissions` — and because the spec declares only
  `flush-policy-logs:execute`, no registry entry was an alternatives set when this
  was probed. That licensed the godoc's "all of them are required"; the one entry
  since marked `ScopedAlternatives` is `SendMdmCommandV2`, below.
- **4 `audit` operations, 1 `proclassic` file upload: matched by hand, agree.**
  Not parser gaps in the policy. The audit policy gates on a path *predicate*
  rather than a literal array, requiring `audit:read` on `environmentPermissions`
  — consistent with the package's known blocker and with environment scope. The
  Classic file-uploads policy enumerates the resource segment as literals
  (`computers`, `mobiledevices`, `policies`, …), so the SDK's one
  templated `POST //fileuploads/{resource}/{idType}/{id}` maps to several rules,
  all `file-uploads:create`.
- **1 `securitycloud` `PUT /v2/groups/{groupId}`: no rule.** Already recorded
  below — the v2 rule was never authored.
- **2 `proclassic` parameterised mobile-device-command forms: no rule at any
  arity.** `POST //mobiledevicecommands/command/{command}/{parameter}/id/{id_list}`
  and its `/{version}/` sibling. The policy authors
  `command/{command}/id/{id_list}` plus hand-written rules for the two commands
  that actually take a parameter (`DeviceName`, `ScheduleOSUpdate`), so the
  generic parameterised shape the SDK emits has no `allow` rule and is a 403 by
  construction for any other command. **Unproven on the wire**, and honestly so:
  the probe credential 403s on the parameterised form *and* on the
  `command/{command}/id/{id_list}` form that does have a rule, and on the
  `DeviceName` rule too, so it holds neither `device-actions:execute` nor
  `destructive-device-actions:execute` and cannot discriminate policy-absence
  from a missing grant. Needs a credential holding both.

Two probes worth keeping from the same invocation (EU, 2026-08-31): the control
`GET /pro/v1/jamf-pro-version` → 200 (`11.31.1-t1787060595569`), and
`GET /pro/v1/gsx-connection` → 200, which is the two-capability AND
(`gsx-connection:read` + `push-certificates:read`) actually being satisfied
rather than inferred. Twelve requests total, per the edge-block volume rule.

The permissions-map article's capability reference is now transcribed into
`gaCapabilityActions` in `tools/generate/privileges_test.go` and asserted against
every generated identifier, so a capability or action arriving from an ingest
cannot land in a consumer's table unchecked. One deliberate difference: the
article's table lists `devices:{c,r,u,d}` while **no route uses `devices:delete`**
— device deletes are `destructive-device-actions:execute`. The table keeps the
article's superset; the absence is the fact.

---

## Jamf Pro (`pro`) and Classic (`proclassic`)

### The GA withdrawal (ingested at v1872)

29 whitelisted methods went with paths Jamf removed — 18 pro (api-roles,
api-integrations, api-role-privileges, `/v2/account-preferences`,
`/v1/oidc/dispatch`, `/v2/environment-type`, `POST /v2/mdm/commands`) and 11
Classic (peripherals, peripheraltypes). **28 of the 29 were wire-confirmed live
on 2026-08-29**, each probed individually with bogus IDs and invalid bodies so
routing was exercised without mutating anything; `GET /v2/environment-type` was
the sole exception and had never been routed.

The withdrawal is deliberate and coordinated across the spec source, the gateway
policy and the product tickets behind both: the same tickets that removed the
operations from the specs deleted the matching hand-written policy rules, in four
commits. One of them names the mechanism outright: each removed operation "is
marked deprecated in the source spec and has a non-deprecated successor whose
policy rule already exists here." Credential management moved to Jamf Account.
Another groups peripherals under *"deprecated or not exposed because of
security"*, so that half is documentation-driven cleanup rather than a rider on
the credential change.

**Malformed XML is the right probe for a Classic write** — rejected at parse time,
before anything can be created, so a POST's routing is provable without mutating
the tenant. Classic's two dialects also make the layer unmistakable: XML for a
success, a Tomcat HTML status page for an error, neither confusable with the
gateway's compact JSON.

**Both landed 2026-08-31, and the SDK dropped them:** `POST /v1/system/initialize`
and `POST /v1/system/platform-initialize`, withdrawn upstream in the spec and in
the gateway policy together — they bootstrap an on-prem server from an activation
code and neither applies to cloud. v1897 removed both paths and their
`InitializeV1` / `PlatformInitializeV1` schemas from `external/jpapi`; the policy
change deleted both allow blocks from the Pro M2M-only policy, returning them to
the package default `allow := false`. `InitializeSystemV1` and
`PlatformInitializeSystemV1` are gone from the SDK — a breaking change with no
downstream consumer in either provider.

**The spec and the policy are ahead of the deployed gateway, and a 400 is not a
reason to re-add them.** Re-probed 2026-08-31 with `GET /pro/v1/jamf-pro-version`
→ 200 as the control in the same invocation: `{}` to `/pro/v1/system/initialize`
answers `400 INVALID_FIELD` on `jssUrl` and `password`, and to
`/pro/v1/system/platform-initialize` `400 INVALID_FIELD` on `eulaAccepted` and
`email` — Jamf Pro's own field validation, so both were still routed and unrefused
hours after the policy merged. A merged rule is not a deployed one; the deny
arrives with the next bundle, and until then a probe only dates the rollout.

That change also names why they were reachable at all: every rule in the Pro
M2M-only policy ends in the policy library's access helper, which is defined as
`permissions != null` — **no permission check whatsoever**. It cites the same
decision that dropped `/v1/system/initialize-database-connection` and
`/v2/environment-type` upstream; neither was ever whitelisted here.

**A further policy change removed the rules for four more deprecated jpapi
operations, and the SDK was already clear of all four**:
`GET /v1/macos-managed-software-updates/available-updates`,
`GET`+`PATCH /v2/account-preferences` and `POST /v1/oidc/dispatch`. `config.json`
whitelists only their non-deprecated successors
(`/v1/managed-software-updates/available-updates`, `/v3/account-preferences`,
`/v2/oidc/dispatch`), so the deprecated four had already left the spec in an
earlier build with nothing to migrate. Worth re-checking per bundle: a policy
deletion for a path the SDK *does* whitelist is a coming 403, not a diff.

### Privileges

pro and Classic converted to the GA `{capability}:{action}` form in v1824 and
were ingested at v1872: 746 pro ops, 606 Classic ops, both `securitySchemes`
scope lists, zero `{action}:pro:{resource}` strings left. Cross-checked against
the bundle's own `_permissions/` oracle — all 193 pro and 188 Classic privilege
strings declared in `scopes.yaml`, `routes.yaml` agreeing on every shared route
with zero disagreements.

The Classic conversion consolidates rather than renames. The computer/mobile
split collapses into single capabilities (`devices`, `device-groups`,
`extension-attributes`, `configuration-profiles`, `applications`,
`advanced-device-searches`, `enrollment-invitations`, `device-actions` /
`destructive-device-actions`), the three vpp resources fold into
`volume-purchasing-locations`, and `read:pro:computers` fans out three ways by
context — `device-history:read` (29 ops), `devices:read` (10),
`advanced-device-searches:read` (4), with `device-history` being new.

Eight Classic ops changed what a caller must hold: the three `/logflush` DELETEs
dropped the policy-delete requirement, the five `/mobiledevicecommands` POSTs
split across `destructive-device-actions:execute` and `device-actions:execute`,
device DELETEs became `destructive-device-actions:execute` (**there is no
`devices:delete` capability**), and `computer-inventory-collection` gained a
`-settings` suffix.

Two quirks that survived the conversion and look like bugs but are not:
`DELETE`/`POST .../patch-software-title-configurations/{id}/dashboard` require
`patch-management-software-titles:**read**`, and `DELETE`/`POST
/v2/patch-policies/{id}/dashboard` require `patch-policies:**read**` — dashboard
membership is modelled as a read on the title, not a delete on it.

### Enum behaviour

- **Unrecognised enum values are silently dropped, not rejected.** Pro
  deserialises an unknown member to null and proceeds; only a *recognised* value
  reaches business-rule validation. A typo in a caller's string therefore changes
  behaviour with no error. This is the whole argument for the generated constants.
- **The server is an oracle for value sets.** An invalid value on a validated Pro
  field returns `possible values can be [ A, B, C ]`. Six fields (computer +
  mobile-device extension attributes × `dataType`, `inputType`,
  `inventoryDisplayType`) were confirmed byte-identical to what we emit.
  `ListSmtpServerAllowedAuthTypesV2` returned all four spec values through the
  gateway on 2026-08-29, confirming that enum complete.
- **Classic validates neither `subset` nor `createdBy`** — garbage returns 2xx
  with the full record, and Classic's Tomcat HTML errors never list valid values.
  Classic has no oracle at all; its constants are documentation.
- **Read and write representations can disagree on casing.**
  `ComputerGeneral.platform` (read) is a bare `string` and returns `"Mac"`;
  `ComputerGeneralCreate.platform` (write) declares `[WINDOWS, MAC, NONE]`. Both
  are faithfully generated, but a consumer comparing a read value against
  `ComputerGeneralCreatePlatformMac` never matches. Do not assume a round-trip.
- **`manageExistingData` carries an unencoded precondition:** writable only on
  update, and only when `inputType` is `SCRIPT` with `enabled` false.
  `RETAIN`/`DELETE` are correct but rejected outside that state.
- `MDMCommandType` is now **unverifiable**: its oracle was the withdrawn
  `POST /v2/mdm/commands` type-resolution error (`known type ids = [...]`). The
  enum still generates from `MDMCommand` on the read side.

### Server bugs worth reporting

- The static-group writes 500 without fields their spec calls optional — see
  [the next section](#static-group-writes-need-fields-the-spec-calls-optional-2026-10-04).
- `POST /v2/mdm/commands` with `{}` answered **500 with an empty `errors` array**,
  while `{"clientData":[],"commandData":{}}` correctly answered `400 INVALID_FIELD`.
  (Recorded before the path was withdrawn.)
- `DownloadIconV1` answers **500** for an icon that uploaded successfully and
  returned a live CDN URL (traceId `3b39c7b12ddad6175c18030c5240c501`, id 2191).
  `TestAcceptance_Pro_IconV1` swallows it through a skip-on-server-error branch —
  contrary to the never-tolerate-real-errors rule — and because a 500 on a GET is
  retryable the test spends ~153 s in the retry loop first.

### Static-group writes need fields the spec calls optional (2026-10-04)

`StaticComputerGroupAssignment` and `StaticGroupAssignment` declare only the
name required, so the SDK carries `assignments` and `siteId` as omitempty
pointers. The server refuses every body without them. Jamf Pro 11.32, through
the EU gateway and environment-scoped, each refusal beside an accepted control
in the same invocation (`{name, assignments: []}` → 201;
`{groupName, siteId: "-1", assignments: []}` → 201):

| operation | body | answer |
|---|---|---|
| `POST /v3/computer-groups/static-groups` | `{name}`, `{name, siteId}`, `{name, assignments: null}` | `500`, `errors: []` |
| `PUT /v3/computer-groups/static-groups/{id}` | `{name}` | `500`, `errors: []` |
| `POST /v2/mobile-device-groups/static-groups` | `{groupName}`, `{groupName, siteId}` | `500`, `errors: []` |
| same | `{groupName, assignments: []}`, or `siteId: ""` | `403 INVALID_PRIVILEGE`, field `siteId` |
| `PATCH /v2/mobile-device-groups/static-groups/{id}` | without `assignments`, or description only | `500`, `errors: []` |
| same | without `siteId` | `400 INVALID_FIELD` "Cannot parse null string" |
| same | without `groupName` | `400 INVALID_FORMAT`, field `groupName` |

**The spec is followed anyway, because the local repair would not repair
anything.** Marking the fields required drops `omitempty`, and then a caller
who leaves them unset sends `assignments: null` and `siteId: ""` — the two rows
above that fail identically. It would only help a caller who already sets the
field. The cost is carried in the four methods' `methodNotes` instead, and
`TestAcceptance_Pro_StaticComputerGroupV3RequiresAssignments` and
`TestAcceptance_Pro_StaticMobileDeviceGroupV2RequiresAssignmentsAndSiteID`
assert every refusal, so either fails the day the server changes. The defect to
report is the server's: a missing field should be a 400 that names it, or
absence should mean "keep what is there".

**The two member-list semantics are opposites.**

- The computer `PUT` **replaces**: a group of `[84,106,107]` written with
  `["117"]` became `[117]`, and `[]` emptied it. The `GET` returns no members
  and Jamf Pro has no static computer membership endpoint, so Classic
  `GET /computergroups/id/{id}` is the only read-back. `ApplyStaticComputerGroupV3`
  takes the same path, so an apply that omits `Assignments` 500s and one that
  sends `[]` empties the group.
- The mobile `PATCH` is **incremental**: `{mobileDeviceId, selected: true}` adds,
  `selected: false` removes, `[]` leaves `[64,65]` as it was.
  `ApplyStaticMobileDeviceGroupV2` pre-fetches the membership into the body,
  which is why it does not hit the 500.

The `PUT` response echoes `siteId: null` for a group the `GET` reports at
`"-1"`.

### The remaining 38 jpapi paths (whitelisted 2026-08-31)

The `pro` whitelist covered all 790 operations in `openapi-jpapi.json` as of that
date; v1897 withdrew two, leaving 788. The
last 38 were probed against `eu.api.jamfcloud.com` with a control
(`GET /pro/v1/jamf-pro-version`) in every invocation. Five disagreements with the
spec, all recorded in `config.json`:

| finding | evidence |
|---|---|
| `PUT /settings/obj/policyProperties` answers **200**, spec declares 201 | write-back of the tenant's own values returned 200 |
| `POST /v1/inventory-preload/history` and `POST /inventory-preload/history/notes` answer **200**, spec declares 201 | same call against `/v2/inventory-preload/history` and `/v1/self-service/settings/history` returns 201, so this is per-endpoint, not a dialect |
| unversioned `GET /inventory-preload` honours **`pagesize` only** — `page-size` is ignored | with four seeded records, `pagesize=2` → 2 rows, `page-size=2` → all 4. `/v1/inventory-preload` honours both |
| unversioned `GET /inventory-preload` sends the bare `{totalCount, results}` envelope, not the *array of* envelopes its `application/json` schema declares | identical body from the `/v1/` twin, which declares it correctly |
| `text/csv` request bodies are schemaless in the spec (`{"type":"object"}`) | `application/json` on `validate-csv` → **415** `Content-Type 'application/json' is not supported`; raw CSV → 412 with per-row codes |

The `expectedStatus` correction on `CreateInventoryPreloadHistoryNoteV1` fixes a
**method that was already shipping broken** — it has expected 201 since it was
whitelisted, so every call failed with "unexpected status code" while the write
itself succeeded.

Two paths are **unrouted at the gateway** while being present in
`_permissions/routes.yaml`. Both are generated and both are pinned by a test
that fails when the block lifts (`acc_pro_gateway_and_hosted_limits_test.go`):

- `GET /v1/dss-declarations/{declarationId}`. Declared with `declarations:read`,
  and the credential holds it — the two `ddmreport` operations requiring the same
  string (`ListDeclarationReportClients`, `GetDeviceDeclarationReport`) both
  answer 200 for it. **Superseded 2026-09-11: this one is now routed and 500s
  unconditionally** — see "`GET /v1/dss-declarations/{declarationId}` is routed
  now" below. The other three refusals below still stand.
- `POST /v1/jamf-pro-server-url/history`, while **GET on the same path is routed
  and answers 200** — a method-level gap. Declared with `jss-url:update`, and the
  credential holds it: `PUT /pro/v1/jamf-pro-server-url` reaches Jamf Pro and
  answers 415 for an unsupported media type, which the gateway would have
  pre-empted.

The tell for both is response shape: the gateway emits compact JSON with a
`traceId` and `errors[].code == BAD_PERMISSIONS`, byte-identical to a
deliberately bogus path (`GET /pro/v1/zzz-not-a-real-endpoint`), whereas Jamf
Pro's own responses are pretty-printed. **That is a cheaper discriminator than a
second credential** for separating an unrouted path from a denied privilege —
but only in one direction: a compact 403 rules out Jamf Pro having answered, it
does not distinguish an unmapped path from an ungranted gateway capability.

Two more are routed and structurally refused, each pinned the same way:

- `PUT /v1/cache-settings` → **403 `HOSTED_ENVIRONMENT`**, "PUT command is not
  available in hosted environments". Pretty-printed, so Jamf Pro's own refusal.
  The GET is fine. Permanently unusable on Jamf Cloud.
- `POST /v1/macos-managed-software-updates/send-updates` → **503**, "This
  endpoint cannot be used if the Managed Software Update Plans toggle is on."
  The toggle check runs **before** field validation, which is what makes an
  empty-body probe safe on either kind of tenant.

**`GET /inventory-preload/csv-template` is not broken — an `Accept` header breaks
it.** An earlier pass here recorded it as server-broken on the strength of a 400
`INVALID_REQUEST_PARAMETER_TYPE` complaining that "csv-template" is not an
integer. The cause was the probe: Jamf Pro maps both
`/inventory-preload/{id}` (produces JSON) and `/inventory-preload/csv-template`
(produces `text/csv`) under one prefix, so `Accept: application/json` is
content-negotiated onto the `{id}` handler. The SDK sends no `Accept` on these
and gets a 200 `text/csv` template. Both header forms were run against the same
tenant to establish it. This is the "SDK-mediated observation is not wire truth"
rule inverted: **curl was the misleading observer**, and the disagreement was
still resolved by diffing the requests.

TeamViewer Remote Administration path parameters are typed `string` in the spec
and the server requires **a positive integer or `-1`** — a UUID gives
`400 INVALID_ID` naming `pathId`, `integrationID` or `configurationId` depending
on the operation. The generated `string` parameters are right; the constraint is
on the value.

### v1942 dropped 146 deprecated operations from the specs; every one is live (2026-09-01)

Build v1942 removed, from both `external/` and `internal/stage/`, every deprecated
operation that had a surviving successor version — 122 from `jpapi`, 20 from
`capi`, 2 from `declaration-reporting`, 2 from `securitycloud-devices`. Nothing
was added, no schema changed, and the 666 surviving `jpapi` operations and 675
schemas were byte-equal to v1897's. The SDK **took** the removals, as a deliberate decision to follow the specs —
so it is now stricter than the gateway on all 146. The evidence that the server
has withdrawn none of them, gathered 2026-09-01 against Jamf Pro
`11.31.1-t1787060595569`:

Probed with a `pro` credential on `eu`, `X-Tenant-Id` header form, with
`GET /pro/v1/jamf-pro-version` → `200 {"version":"11.31.1-…"}` as the control in
the same invocation. Every path below is one v1942 deleted:

| path | status | payload |
|---|---|---|
| `GET /pro/v1/computers-inventory?page-size=1` | 200 | `totalCount: 4`, first row `id 5` |
| `GET /pro/v2/computers-inventory?page-size=1` | 200 | identical body to v1 |
| `GET /pro/v3/computers-inventory?page-size=1` | 200 | identical body to v1 |
| `GET /pro/v4/computers-inventory?page-size=1` | 200 | identical body — the successor, as a second control |
| `GET /pro/v1/groups?page-size=1` | 200 | `totalCount: 382` |
| `GET /pro/v2/groups?page-size=1` | 200 | identical body — successor |
| `GET /pro/v1/inventory-preload?page-size=1` | 200 | `totalCount: 0` |
| `GET /pro/v2/inventory-preload/records?page-size=1` | 200 | identical — successor |
| `GET /pro/v1/computer-inventory-collection-settings` | 200 | preferences object |
| `GET /pro/v2/computer-inventory-collection-settings` | 200 | identical — successor |
| `GET /pro/v1/mobile-device-groups?page-size=1` | 200 | bare array, 2+ groups |
| `GET /pro/v2/patch-software-title-configurations` | 200 | `[ ]` |
| `GET /pro/v2/mobile-device-prestages?page-size=1` | 200 | `totalCount: 6` |
| `GET /pro/v1/mdm/commands?page-size=1` | 400 | `{"httpStatus":400,"errors":[]}` — its required-filter validation, i.e. routed and unrefused |
| `GET /proclassic/computers` | 200 | 4 computers |
| `GET /proclassic/computers/subset/basic` | 200 | 4 computers, basic subset |
| `GET /proclassic/patches` | 200 | `{"patch_management_software_titles":[]}` |
| `GET /proclassic/patchsoftwaretitles` | 200 | `{"patch_software_titles":[]}` |
| `GET /proclassic/patchpolicies` | 200 | `{"patch_policies":[]}` |

The deprecated version and its successor return **byte-identical bodies** wherever
both were sampled, so these are aliases at the gateway, not a legacy shape being
wound down.

Two further checks, each independent of the specs:

- **Four more confirmations on 11.31.1 (2026-09-01), control in the same
  invocation.** `GET /pro/v3/computers-inventory` → 200 with the same 4 records
  v4 returns. `GET /pro/v2/patch-software-title-configurations` → 200 **carrying
  a `deprecation` response header**, `date="Tue, 14 Jul 2026 00:00:00 GMT"` — the
  server is announcing the deprecation it has not enacted.
  `GET /pro/v1/computer-inventory-collection-settings` → 200 still exposing
  `applicationPaths`, `pluginPaths` and `fontPaths` as three sibling collections;
  the v2 response exposes only `applicationPaths`, which is why a v1-created FONT
  or PLUGIN path is invisible to a v2 reader and has to be cleaned up by id.
  And the sharpest: **`POST /pro/v1/…/custom-path` with `{"scope":"FONT"}` → 201**,
  the full three-scope vocabulary alive in the very build whose spec deleted the
  `CreatePathScope` enum. See the scope section below.
- **`internal/dev` in the same bundle carries every removed operation.**
  `internal/dev/jpapi` has all 788 and `internal/dev/capi` all 606 — op-for-op
  the v1897 `external/` sets — while `external/` and `internal/stage/` carry 666
  and 586. Re-checked on v1958: unchanged. So the deletion happens between dev
  and the prod/stage publish, which also explains `routes.yaml`: it is generated
  on the dev side of the filter. Diffing `internal/dev` *file contents* is still
  useless (its `x-generated` block churns every build) but comparing **operation
  sets** across environments is exactly what it is good for.
- **The gateway's authorization policy** is unmoved — its tip is still v1897's
  `/v1/system/initialize` deny, with no successor commit. The hand-written OPA
  allow blocks for `v1`, `v2` and `v3` `computers-inventory` (including the
  capability and wrong-token-guard variants) are all present.
- **The bundle's own `_permissions/routes.yaml`** is byte-different from v1897 and
  `sort`-identical: a pure reordering. 1474 route-method entries on both sides,
  zero removed, zero added, zero permission changes — `/computers`, `/patches`,
  `/patchpolicies` and `/v1/computers-inventory` all still declared with their
  capabilities. Since `routes.yaml` is generated from the specs'
  `x-required-privileges`, its generation must precede the filter, which places
  the deletion at the publish stage.

The only derivative change: `capi`'s OAuth scope list went 188 → 185, losing
`patch-management-software-titles:{create,update,delete}` — referenced solely by
the removed operations. `patch-management-software-titles:read` survives, on
`GET /patches/name/{name}`.

A fourth signal came out of the ingest itself: the withdrawn Security Cloud v1
group operations carried **`x-sunset-date: 2027-08-25`** next to
`x-successor-endpoint`, in the very build that deleted them — a spec deleting a
path a year before its own declared sunset.

**Report upstream, and re-diff every subsequent bundle.** The removal is a
publish-stage filter, not a withdrawal, and the SDK following it is a decision
rather than a corroboration.

### v1988 dropped 12 more `capi` operations; all twelve are live (2026-09-01)

Build v1988 removed, from both `external/capi` and `internal/stage/capi`, the
alternate-identifier computer lookups — `GET`, `PUT` and `DELETE` on each of
`/computers/macaddress/{macaddress}`, `/computers/name/{name}`,
`/computers/serialnumber/{serialnumber}` and `/computers/udid/{udid}`. 586 → 574
operations. `POST` survives on all four paths, so the paths themselves remain and
the unified rollups' path counts did not move. Nothing else in the spec changed:
a semantic diff with `description`/`example`/`title`/`summary` stripped reports
zero changed operations and zero changed schemas across all 169, and the OAuth
scope list is unchanged at 185. Nothing else in the bundle changed outside
`internal/dev`, the manifest and the two rollups.

The SDK **held** `capi` at v1897, so these twelve remain generated. The evidence
that the server has withdrawn none of them, gathered 2026-09-01 against Jamf Pro
`11.31.1-t1787060595569` with a `pro` credential on `eu`, `X-Tenant-Id` header
form, and `GET /pro/v1/jamf-pro-version` → `200` as the control in the same
invocation — twice, once before the reads and once after the writes:

| request | status | payload |
|---|---|---|
| `GET /proclassic/computers/serialnumber/Z4HDVQQPQ6` | 200 | `computer.general.id 31`, full General subset |
| `GET /proclassic/computers/udid/5F4308BD-…-45E83C06AED6` | 200 | same computer, byte-identical body |
| `GET /proclassic/computers/macaddress/CA:13:8A:B9:B5:10` | 200 | same computer |
| `GET /proclassic/computers/name/FVFZCAK0LYWH` | 200 | `id 4` — the name is not unique on this tenant, and the server resolves it to the lowest id |
| `GET /proclassic/computers/serialnumber/NOSUCHSERIAL0` | 404 | Jamf Pro's HTML `Status page` / `Not Found` |
| `GET /proclassic/computers/udid/00000000-0000-0000-0000-000000000000` | 404 | same HTML |
| `GET /proclassic/computers/macaddress/00:00:00:00:00:00` | 404 | same HTML |
| `GET /proclassic/computers/name/zzz-no-such-computer-probe` | 404 | same HTML |
| `PUT` on each of the four bogus identifiers, `text/xml` body | 404 | same HTML, 4/4 |
| `DELETE` on each of the four bogus identifiers | 404 | same HTML, 4/4 |

**The 404 is the routed tell, and it is the application's, not the gateway's.** An
unrouted gateway path answers a *repeated* `403 BAD_PERMISSIONS`; a wrong base
path answers plain-text `404 page not found`. This is Jamf Pro's own styled HTML
error page, which means the gateway routed the request and the application looked
the computer up and did not find it. Probing the destructive verbs against a
nonexistent identifier is what makes them safe to probe at all: there is nothing
to mutate or delete, and resource resolution answers before anything else runs.
The tenant is unchanged — `GET /proclassic/computers` returns the same four
computers before and after.

Three further signals, none of them the wire:

- **`internal/dev/capi` in the same bundle carries all 606 operations** — the
  v1897 `external/` set, op-for-op — while `external/` and `internal/stage/` carry
  574. The publish-stage filter caught in the act again.
- **The same bundle's privilege oracle still declares all twelve.**
  `external/_permissions/routes.yaml` is byte-different from v1981 but
  `sort`-identical: 6244 lines both sides, zero entries removed, and each of the
  four paths still lists `POST`, `GET`, `PUT` and `DELETE` with
  `devices:create`/`users:create`, `devices:read`, `devices:update`/`users:update`
  and `destructive-device-actions:execute` respectively. `_permissions/scopes.yaml`
  is byte-identical.
- **The gateway's authorization policy has nothing.** Its tip is unmoved, and the
  Classic computers policy retains every allow block for all four verbs on all
  four paths.

**Unlike v1942's removals, none of these declares a successor.** Each carries
`deprecated: true` and `x-deprecation-date: 2025-02-11T00:00:00.000Z`, and no
`x-successor-endpoint`. The functional replacement is an RSQL filter on Pro
`GET /v1/computers-inventory` — a capability, not a declared migration path. Note
also that `GET /computers/match/{match}` and `GET /computers/match/name/{matchname}`
carry the identical deprecation date and were **not** removed, so the filter is not
even consistent within the family.

**These twelve were taken into `config.json` on 2026-09-02** — see *The v1993
config alignment* below — so they are no longer pinned. Both tests that pinned
them, `TestAcceptance_Classic_AltIdentifierComputersStillRouted` and
`TestAcceptance_Classic_GetComputerByName`, were deleted with the methods they
called; a withdrawn operation cannot be pinned from inside the SDK. The evidence
above stands as the record that the wire still served all twelve on the day the
SDK stopped generating them.

**Report upstream** alongside the v1942 finding: same defect, same bundle
generation stage, and this time the deleted operations have no successor to
migrate to.

### What v1942's removal cost, probed the same day

Three capability gaps opened, each now pinned by a test that fails when it
closes. All probed 2026-09-01 with `GET /pro/v1/jamf-pro-version` → 200 as the
control in the same invocation.

**Security Cloud has no working device-group update.**
`PUT /v1/groups/{groupId}` is gone and its declared successor
`PUT /v2/groups/{groupId}` is unrouted — 403 `BAD_PERMISSIONS`, 7/7 on
2026-08-29, unchanged. `ApplyDeviceGroupV2` used the v1 write for its update
branch and now uses the v2 one, so Apply cannot update. The standalone pin
`TestAcceptance_SecurityCloudUpdateDeviceGroupV2` survives but its control had
to weaken from a v1 *write* to a v1 read: no working write remains to control
with.

**Patch software titles are unseedable.** The only path that minted an id the
Pro v3 configuration endpoints address was Classic's
`POST /patchsoftwaretitles/id/0`, now withdrawn. The alternatives do not work:

| probe | result |
|---|---|
| `GET /proclassic/patchavailabletitles/sourceid/1` | 200, `size: 1552`; every entry is `{name_id, last_modified, current_version, app_name, publisher}` — **no numeric id field of any kind**, in JSON or XML |
| `POST /pro/v3/patch-software-title-configurations` with `softwareTitleId` = a catalogue `name_id` (`376`, `518`, `575`) | `400 SOFTWARE_TITLE_ID_NOT_FOUND` attributed to `softwareTitleId`, all three |
| … with `softwareTitleId: "Firefox"` | `400 INVALID_ID`, *"id field must be string of positive numeric value or -1"* |
| `GET /pro/v1/patch-software-titles` | `403 BAD_PERMISSIONS` (unrouted) |
| `GET /pro/v2/patch-software-titles` | `403 BAD_PERMISSIONS` (unrouted) |
| `GET /pro/v3/patch-software-title-configurations` | 200 `[ ]` — nothing pre-existing to borrow, and borrowing would mean mutating a tenant's own configuration |

**`patchavailabletitles` cannot supply a `softwareTitleId`, and the reason is
structural rather than empirical.** Of the 1552 `name_id` values in the Jamf
source catalogue, **916 are non-numeric** — `0F5`, `0F6`, `2B8`, `2DE`, `41D`,
`62C` and so on, hex-ish patch-*definition* keys — while `softwareTitleId` must be
a positive numeric string. So 59% of the catalogue cannot even be expressed as a
`softwareTitleId`, and the 636 that happen to be all-digits are rejected anyway
(`376`, `518`, `575` above). The two are different identifier spaces:
`name_id` names *what to subscribe*, `softwareTitleId` names *a subscription*, and
only Classic's `POST /patchsoftwaretitles/id/0` creates one.

`softwareTitleId` must be a **positive numeric string** naming a Jamf Pro
software-title record — `Firefox` returns `400 INVALID_ID` *"id field must be
string of positive numeric value or -1"*, so it is an id space, not a name. The
catalogue is healthy on the probe tenant (internal source id 1, "Jamf",
`enabled: true`, 1551 available titles), which rules out tenant state: what is
missing is the step that *subscribes* a catalogue title and mints the id, and
the only endpoint that does it is the withdrawn Classic POST. A grep of the whole
v1942 bundle — `internal/dev` included — finds no `*softwaretitles*` path other
than the two Classic ones.

**`softwareTitleId` IS the Classic title id, and the only call that mints one
creates the v3 configuration in the same act.** Proved end to end 2026-09-01 with
a control in the same invocation:

| step | result |
|---|---|
| `POST /pro/v3/patch-software-title-configurations` `softwareTitleId: "575"` (a catalogue `name_id`) | `400 SOFTWARE_TITLE_ID_NOT_FOUND` |
| `POST /proclassic/patchsoftwaretitles/id/0` `{name, name_id: 575, source_id: 1}` | **201**, `<id>146</id>` |
| `GET /pro/v3/patch-software-title-configurations` | shows `id=146`, **`softwareTitleId=146`**, `softwareTitleNameId=575` — the same object |
| `POST /pro/v3/…` `softwareTitleId: "146"` | `400 ALREADY_EXISTS_FOR_SITE` (`field: displayName`) |
| `DELETE /pro/v3/patch-software-title-configurations/146` | 204, and the **Classic list is empty too** |

So the v3 create requires an id that only exists once the object exists. **There
is nothing for a create to migrate onto** — this is not "no usable create path
yet", it is structurally impossible on the current surface.

**Therefore the `capi` hold is permanent, not provisional.** It lifts only if
Jamf gives the configurations surface an id-minting create (or publishes a routed
catalogue endpoint that hands out `softwareTitleId`s) — not on the next bundle,
and not on a policy change. Record it that way.

Pro v3 is otherwise a superset of the Classic resource — `displayName`,
`softwareTitleNameId`, `uiNotifications`/`emailNotifications`, `categoryId`,
`siteId`, `extensionAttributes`, and `packages[] {packageId, version,
displayName}` covering the provider's `version_packages`, plus seven
sub-resources Classic never had; only `source_id` lacks an equivalent (v3 has
`patchSourceName` / `patchSourceEnabled`). The blocker is the identifier alone.

Also re-confirmed on 11.31.1: `GET /pro/v4/patch-software-title-configurations`
→ **403**, unchanged from the 11.30.2 observation.

**`GET /patches/name/{name}` answers 500 unconditionally.** First recorded
2026-09-01 as "500, not 404" — `500` for an obviously-absent name 3/3 and again
for a plausible one (`Firefox`), on a tenant whose `/patchsoftwaretitles` list
was empty — which framed it as a wrong status for a missing title.

**~~for a name the tenant does not have~~ — re-probed 2026-09-04, it is not
state-dependent at all**, on a tenant that *does* have a title and with
controls in the same invocation:

```
GET /proclassic/patches                          → 200  <patch_management_software_titles><size>1</size>
                                                          …<id>1</id><name>Microsoft Defender</name>…
GET /proclassic/patches/id/1                     → 200  (control)
GET /proclassic/patches/name/Microsoft%20Defender → 500  Jamf Pro's own HTML
GET /proclassic/patches/name/010%20Editor         → 500  (a freshly seeded title)
GET /proclassic/patches/name/NoSuchTitleXyz       → 500
```

So the endpoint is broken for every name, present or absent, while the by-id
form on the same path works. Report upstream.

**Now pinned.** `TestAcceptance_Classic_PatchByName` used to reach
`skipOnServerError` and skip, which is the right convention for a *transient*
5xx and exactly wrong for a permanent one — the test could never report the
fix. It now asserts the 500 and fails if the call ever succeeds. The name it
probes with comes from Pro v3's configuration list; `ListPatches` is back at
v2082 and could source it too, but the v3 list is the surface a caller would
use.

**Classic computers: the withdrawal is incoherent, and it was taken anyway.**
v1942 removes `GET` and `PUT /computers/id/{id}` while keeping `POST` and
`DELETE` on the same path, and removes both `GET /computers/subset/basic` and
`/computers/id/{id}/subset/{subset}` with no equivalent anywhere. Taken on
2026-09-02 regardless — see *The v1993 config alignment* below. The migration
this section predicted is the one that was used and it works:
`GET /proclassic/computers/match/*` answers 200 with `id`, `name`, `udid`,
`serial_number` and `mac_address` per row, and `MatchComputers` returns the same
`*Computers` type `ListComputers` did, so it was a drop-in enumeration
replacement across six subset/filter fixtures and `ComputerCRUD`. What was lost
is real and has no replacement: the two subset reads, every by-identifier read,
and both by-identifier updates. `MatchComputers` is the only computer lookup
left in the package.
`GET /proclassic/patchpolicies/id/99999999/subset/General` → 404, as expected.

### The v1993 config alignment (2026-09-02)

The whitelist was aligned to `external/capi` at v1993 **without ingesting the
spec** — `testing/Classic-openapi.json` stays at v1897. **31 of the 32 withdrawn
operations were dropped** from `config.json`, leaving `proclassic` at 575. The
single operation kept back is `POST /patchsoftwaretitles/id/{id}`, held for one
reason only: nothing else can mint a `softwareTitleId` for the Pro v3
patch-configuration endpoints. The other four in that family — the collection
`GET`, and `GET`/`PUT`/`DELETE` on the item path — went with the rest. So the
surface mirrors the published spec except for that one `POST`, and the hold is
one operation wide.

The v1993 diff itself is a pure withdrawal — verified 606 → 574 operations and
273 → 262 paths, zero operations added, **zero semantic change to any of the 574
survivors**, and `components/schemas` identical at 169 both sides. The only
non-operation change is the OAuth scope list, 188 → 185: the three
`patch-management-software-titles:{create,update,delete}` write scopes orphaned
by the removals. `info.version` is `11.28.0` on both sides.

| family | ops dropped | what is left |
|---|---|---|
| `computers` | 17 | `POST` + `DELETE /computers/id/{id}`, `POST` on each of the four alternate-identifier paths, `GET /computers/match/{match}`, `GET /computers/match/name/{matchname}` |
| `patches` | 6 | `GET /patches/name/{name}` only |
| `patchpolicies` | 2 | `GET`/`PUT`/`DELETE /patchpolicies/id/{id}`, its subset read, `POST /patchpolicies/softwaretitleconfig/id/{id}` |
| `patchreports` | 2 | nothing |
| `patchsoftwaretitles` | 4 | **`POST /patchsoftwaretitles/id/{id}` only — held** |

**None of the 31 declares a successor.** `x-successor-endpoint` does not exist as
a key anywhere in `capi`, in either version, in any environment — so the
additive-versions rule's deprecated-with-successor override does not reach them,
and following the spec here is the same deliberate override v1942 was.

**The three signals that the server has withdrawn nothing still hold**, so the
SDK is now materially stricter than the gateway on these 31: `internal/dev/capi`
in the v1993 bundle carries all 606 operations, all 169 schemas and all 188
scopes, byte-equal to the v1897 baseline modulo host and title;
`external/_permissions/routes.yaml` still types `proclassic` at **273 routes** —
the unfiltered count — and grants every one of the 31; and `internal/stage/capi`
carries the identical removals, so this is a publication filter and not a
prod-lagging rollout.

What the Go tree lost: 31 methods, their 31 privilege-registry entries, 59 types
(`Computer` and its whole nested tree, `ComputersBasic`,
`PatchManagementSoftwareTitles`, `PatchPolicies`, `PatchReport` and their
children), and the `ComputerHardwareSipStatus` enum. `ComputerPost` survives —
the five surviving `POST`s take it. `Computers` survives via `MatchComputers`.
`patchreports.go` and its test were removed by `pruneStale`, which is the guard
working as designed. `PatchSoftwareTitles` and its two children went with the
collection read; `PatchSoftwareTitle` itself stays as the surviving `POST`'s
request and response type.

**Classic can no longer enumerate patch software titles at all**, which is what
makes the `POST`-only shape bite. Every Classic fixture and cleanup that went
through that family now goes through Pro v3: `Classic_PatchByName` takes its
name from `pro.ListPatchSoftwareTitleConfigurationsV3` (`SoftwareTitleName` is
the same software-title name `GET /patches/name/{name}` keys on), and
`Classic_ProbeCreate_CreatePatchSoftwareTitleByID` cleans up with
`pro.DeletePatchSoftwareTitleConfigurationV3` — the same id, and deleting there
removes the Classic record, as `seedPatchSoftwareTitleFixture` already relied
on. `Classic_ListPatchSoftwareTitles` was deleted with its operation. The seed
helper itself is unaffected: it only ever needed the `POST`.

**31 nested types were also renamed, and the reason is a generator fix this
change forced.** `ComputerGeneralManagementStatus` and 30 siblings became
`ComputerPostGeneralManagementStatus` etc. Those inline sections are declared on
the read schema and reach `computer_post` through `applyPostSymmetry`'s shared
pointers, so `hoistInlineObjects` named them after whichever parent it reached
first in sorted order — `computer`. With `computer` unreachable the name was
being taken from a schema the SDK no longer emits, and worse, only in the
`testing/` path: `publishSpecs` prunes before writing `api/*.json`, so CI —
which generates from `api/` — produced the `ComputerPost*` names and
`git diff --exit-code -- jamfplatform/` failed on 31 renames nothing in
`config.json` mentions. `pruneUnreferencedSchemas` now runs on both paths
between post-symmetry and hoisting, which makes the two inputs identical by
construction; `collectRefs` takes the whitelist because an OAS3 document is
loaded whole and a withdrawn operation's `$ref`s would otherwise keep its
schemas alive. Blast radius was `proclassic/types.go` alone — no other package
moved a byte — and no downstream repo names any of the 56 removed or 31 renamed
types. Mechanism and the ordering invariant:
[STYLE.md](STYLE.md#schema-handling). **The local generate cannot see this class
of break**, since it reads `testing/`; force the `api/` fallback whenever a
change alters which operations are whitelisted.

**Acceptance coverage.** Seven test functions and one whole file went as
superseded: `acc_proclassic_alt_identifier_test.go` in full (both its tests
existed only to pin withdrawn operations), plus `Classic_GetComputerByID`,
`Classic_ListComputers`, `Classic_ListPatches`, `Classic_ListPatchPolicies`,
`Classic_GetComputersBasic`, `Classic_ListPatchSoftwareTitles`,
`Classic_ComputerByIDSubset`,
`Classic_ComputerByMacAddress`, `Classic_ComputerByUDID`,
`Classic_PatchComputersByIDVersion`, `Classic_PatchReportByTitleIDVersion` and
`Classic_ProbeCreate_CreatePatchByID`. Nine fixtures were repointed rather than
deleted: six subset/filter tests and `Classic_GetComputerHistoryByID` moved from
`ListComputers` to `MatchComputers(ctx, "*")` — same `*Computers` return type, so
the change is one line each; `Classic_PatchByName` moved from `ListPatches` to
`ListPatchSoftwareTitles`; and `Classic_PatchPolicyByIDSubset` now sources its id
from `pro.ListPatchPoliciesV2`, because **both** Classic patch-policy
enumerations were withdrawn and the Classic surface can no longer discover a
patch policy id at all. `Classic_ComputerCRUD` was rewritten to the two verbs
that survive on its path — create, then recover the id through `MatchComputers`,
then delete, with absence from a later match as the post-delete assertion since
no read remains.

**One coverage gap is worth naming and it predates this change.**
`CreateComputerByName`, `CreateComputerBySerialNumber`,
`CreateComputerByMacAddress` and `CreateComputerByUDID` have no acceptance test
and had none at v1897 either. That mattered less when those paths carried four
verbs; they now carry `POST` alone, so the untested method *is* the whole
surface. Same for `GetPatchPolicyByID` and `UpdatePatchPolicyByID`, untested before and
after. `GetPatchSoftwareTitleByID` and `UpdatePatchSoftwareTitleByID` were in
that list too and are now simply gone.

### Custom inventory paths: the scope vocabulary narrowed at v2, v1 still serves all three

`computer-inventory-collection-settings/custom-path` takes a `scope`, and the two
versions do not accept the same set. Probed 2026-09-01 on 11.31.1 with
`GET /pro/v1/jamf-pro-version` → 200 as the control:

| request | result |
|---|---|
| `POST /pro/v1/…/custom-path` `{"scope":"APP"}` | **201** |
| `POST /pro/v1/…/custom-path` `{"scope":"FONT"}` | **201** |
| `POST /pro/v1/…/custom-path` `{"scope":"PLUGIN"}` | **201** |
| `POST /pro/v2/…/custom-path` `{"scope":"APP"}` | **201** |
| `POST /pro/v2/…/custom-path` `{"scope":"FONT"}` | **400 `INVALID_FIELD`** |
| `POST /pro/v2/…/custom-path` `{"scope":"PLUGIN"}` | **400 `INVALID_FIELD`** |
| `POST /pro/v2/…/custom-path` `{"scope":"BOGUS"}` | **400 `INVALID_FIELD`** |
| `POST /pro/v2/…/custom-path` `{"scope":"app"}` | **400 `INVALID_FIELD`** |

**So v2 accepts exactly `[APP]`, and it is case-sensitive** — lowercase `app` is
refused identically to `BOGUS`. The 400 is **field-attributed** (`field: "scope"`,
unlike the jsc-dns/jsc-ztna `INVALID_FIELD` shape which names nothing) and it
**names the whole accepted set while leaking the Java DTO class**:

```
Cannot deserialize value of type
`com.jamfsoftware.jamfmanagementframework.web.computerinventorycollectionsettings.dto.PathScopeV2Dto`
from String "FONT": not one of the values accepted for Enum class: [APP]
```

Two things follow. **The narrowing is a real v2 API change, not a publish
artifact** — v1 serves `FONT` and `PLUGIN` on the same instance, minutes apart.
And v1942 deleting the multi-value `CreatePathScope` enum along with the V1 type
left the surviving `CreatePathV2.Scope` a bare `string` with its one legal value
recorded only in prose; that is one of the three cases that forced the generator
to start emitting single-value and numeric enum constants (see
[STYLE.md](STYLE.md#skips-and-why-every-skip-still-reaches-the-caller)).

Cleanup note: a `FONT` or `PLUGIN` path created through v1 does **not** appear in
the v2 settings response, so a probe that tidies up by reading v2 will leave them
behind. Read `/pro/v1/computer-inventory-collection-settings`, which lists all
three collections, and delete by id.

### App Installers: the write surface exercised (2026-09-03)

The ingest at v2043 covered the reads and probed the deployment-scoped ones with
an impossible ID. The write surface has now been run end to end on the eu
sandbox under `JAMFPLATFORM_ACC_PRO_APP_INSTALLERS_WRITE_OK`, creating a
**disabled, unscoped `SELF_SERVICE`/`MANUAL` draft** — which installs nothing —
and deleting it in the same test. Four things came out of it that the spec does
not say, all confirmed curl-direct with
`GET /pro/v1/jamf-pro-version` → 200 and
`GET /pro/v1/app-installers/bogus-control` → 403 as controls in the same
invocation.

**Both history-note `POST`s answer `200`, and the spec declares only `201`.**
`POST /v1/app-installers/deployments/{id}/history` and
`POST /v1/app-installers/global-settings/history` each return the created
`ObjectHistory` under HTTP 200. The spec's `responses` map carries `201` (plus
`404`/`503`) and no `200` at all, so the generator derived `http.StatusCreated`
and **both methods failed on every successful call** — the transport reported
`API request failed with status 200 OK` while quoting the object it had just
created. Same defect class as `CreateInventoryPreloadHistoryNoteV1`, and the same
fix: an explicit `"expectedStatus": 200` in `config.json`. Note that *deleting*
the override is inert — absent one, the generator reads the spec's 201 — so the
value has to be stated. Report upstream. `POST /v1/app-installers/deployments`
itself is genuinely `201`, so this is per-operation, not a family-wide error.

**The create returns a real `id`; the `href` beside it is not callable.**
`HrefResponse` carries both, and the body is
`{"id": "7", "href": "https://<instance>.jamfcloud.com/api/v1/app-installers/deployments/7"}`
— the Jamf Pro **instance** hostname with an `/api` prefix, not the gateway root.
So take `created.ID` and never dereference the href: the SDK's base URL cannot
reach that host, and the `/api` segment does not exist on the GA gateway.

**An omitted `smartGroupId` reads back as `"-1"`, never `""`.** `-1` is this
API's no-assignment sentinel — the same one `categoryId` and `siteId` document in
their own descriptions, but `smartGroupId`'s description says only that a null
means the installer will not be deployed. So an unscoped-draft assertion has to
accept both spellings; treating `""` as the only unscoped value fails on a
deployment that is in fact targeting nothing.

**Both installation retries answer `404` with an empty `errors` array when there
is nothing to retry**, and that is Jamf Pro's own response rather than a routing
gap. `POST /v1/app-installers/deployments/{id}/computers/installation-retry`
returned `{"httpStatus": 404, "errors": []}` for a deployment `GET` returned 200
for in the same invocation, and the idless
`POST /v1/app-installers/deployments/computers/installation-retry` answered
identically. The unrouted tell in this namespace is `403 BAD_PERMISSIONS`, which
the bogus-path control returned, so these requests are routed and refused on
state. The spec documents no status for the empty case. Both are asserted as 404
in `TestAcceptance_Pro_AppInstallers_Writes`, so a change to 2xx fails the test
rather than passing silently.

Still unexercised, and needing a deployment that targets real machines:
`RetryAppInstallerDeploymentComputerInstallationV1` and
`UpdateAppInstallerDeploymentVersionV1`. Both keep their impossible-ID probes.
Also still unverified: whether a post-GA **tenant** credential reaches any of
this — only an environment credential has been live since the gateway opened.

### The restored Classic patch family (2026-09-04)

v2082 republished every Classic patch-management operation v1942 withdrew
(upstream's restoration change). Probing them before writing coverage found three
defects, two of which had been shipping silently in the SDK since the day
those methods first appeared, and none of which a status-only test could see.

All probes on Jamf Pro 11.31.1 through an **environment** credential, with
`GET /proclassic/patchsoftwaretitles` at 200 in the same invocation as the
control and a fixture minted through `POST /patchsoftwaretitles/id/0`.

**1. `GET /patchpolicies/softwaretitleconfig/id/{id}` answers a collection,
not the singular object the spec declares.**

```
GET /proclassic/patchpolicies/softwaretitleconfig/id/1  → 200
<?xml version="1.0" encoding="UTF-8"?><patch_policies><size>0</size></patch_policies>
```

The spec declares `#/components/schemas/patch_policy` for both
`application/xml` and `application/json`. The wire root element is
`patch_policies`. `responseType` is now `patch_policies`, so
`ListPatchPoliciesBySoftwareTitleConfigID` returns `*PatchPolicies` — which
its name always promised.

**2. `GET /patches/id/{id}/version/{version}` answers `<software_title>`, and
the pre-v1942 config said `computers`.**

```
GET /proclassic/patches/id/1/version/101.26062.0012  → 200
<?xml version="1.0" encoding="UTF-8"?><software_title><id>1</id><name>Microsoft Defender</name>
  <name_id>256</name_id><source_id>1</source_id>…<versions><version><software_version>…
```

It is the title filtered to one version. The spec declares **no schema at
all** for this operation, so `"responseType": "computers"` was the SDK's own
guess rather than a spec transcription, and it was wrong. Now `software_title`,
and the method is renamed `GetPatchComputersByIDVersion` →
**`GetPatchByIDVersion`**: a name promising computers over a `SoftwareTitle`
return is worse than a rename, and no consumer can have depended on the old
one because it never returned data.

**Why neither failed loudly, and the general lesson.** Generated Classic types
carry `XMLName xml.Name` with no struct tag. Go's `encoding/xml` does not
validate an untagged root, and none of `<patch_policies>`'s or
`<software_title>`'s children map onto the wrongly-chosen struct's fields — so
both calls decoded a **zero-valued struct and returned `nil` error**. A
consumer saw an empty result, not a failure. So: **a restored operation needs
its response *shape* probed, not just its status**, and a `responseType`
override the spec does not corroborate is a guess until the wire agrees with
it.

**3. `POST` and `PUT /patches/id/{id}` are refused whatever the body.** Jamf
Pro's own HTML `400`, not a gateway JSON error, so this is routed and refused
by Jamf Pro itself:

```
PUT /proclassic/patches/id/79
  <software_title><name>010 Editor</name><notifications>
    <email_notification>false</email_notification></notifications></software_title>
  → 400  "Error in XML file"

PUT, same path, root <SoftwareTitle> (what the Go type marshals)   → 400  "Error in XML file"
PUT, same path, <software_title><name>010 Editor</name></software_title> → 400  "Error in XML file"

POST /proclassic/patches/id/0
  <software_title><name>010 Editor</name><name_id>518</name_id><source_id>1</source_id></software_title>
  → 400  "Error in XML file.  Possible mismatch between resource specified in
          the URL and XML file"

DELETE /proclassic/patches/id/999999  → 404  (Jamf Pro's own HTML — routed)
GET    /proclassic/patches/id/79      → 200  (control, same invocation)
```

Three body shapes, including the spec's own root element and a minimal
one-field body, all rejected identically. So this is not a marshalling problem
the SDK can fix and not a body-shape guess: **`/patches` is a read-and-delete
surface whose spec declares four verbs.** Report upstream.
`TestAcceptance_Classic_PatchByIDWrites` asserts both refusals as 400 and
fails if either starts working, at which point it becomes a real round-trip.

**What does work, all 200 with real data**: `GET /patches`,
`GET /patches/id/{id}` (with the version catalogue —
`total_versions: 113` on the sampled title, which
`GET /patchsoftwaretitles/id/{id}` does not carry),
`GET /patchsoftwaretitles`, `GET /patchsoftwaretitles/id/{id}`,
`PUT`/`DELETE /patchsoftwaretitles/id/{id}`, both `/patchreports` forms, and
`GET /patchpolicies`. The version-scoped report narrows `total_versions`
114 → 1, which is the assertion that proves the path segment is honoured
rather than ignored.

### Export-report was never callable, and `Accept` is why (2026-09-09)

`GET /v3/patch-software-title-configurations/{id}/export-report` declares an
`in: header` `accept` parameter the SDK had no way to send, and **without one
the endpoint answers 400**. So `ExportPatchSoftwareTitleReportV3` had failed
every call it ever made. Go sends no `Accept` unasked and the transport sets
none on Pro paths, so there was no accidental default to rescue it.

**The recorded diagnosis was wrong, and it had stood since 11.30.2.**
`assertPatchExportReport` said "both V2 and V3 answer 400 when the
configuration's patch report has no rows … the rejection is a property of an
empty report", tolerating the 400 whenever `reportRows == 0`. The probe behind
that never set `Accept`. Re-probed on config `1` (patch report `totalCount: 0`)
with `GET /pro/v1/jamf-pro-version` at 200 as the control:

| `Accept` | `columns-to-export` | status | body |
|---|---|---|---|
| absent | two columns | **400** ×2 | `{"httpStatus":400,"errors":[]}` |
| `text/csv` | two columns | **200** | `computerName,version` — 21 bytes, `Content-Type: text/csv` |
| `text/tab` | two columns | **200** | `computerName\tversion` — 21 bytes, `Content-Type: text/tab` |
| `text/csv` | omitted | **400** | Tomcat's HTML 400 |
| `text/csv` | `columns-to-export=` | **500** | `java.lang.IllegalArgumentException: There has to be at least one column to export` |
| `text/csv` | `nonsuchColumn` | **200** | `nonsuchColumn` — column names are not validated |

So a zero-row report exports fine, as a header-only body, and the two media
types genuinely differ — same 21 bytes, comma versus tab. **TSV was
unreachable** until the `accept` parameter existed.

**Error serialisation follows `Accept` too**, which is the tell that the header
was always being read: absent or `application/json` gives Jamf's JSON error
envelope, while `text/csv`, `text/tab` and `application/pdf` all give Tomcat's
HTML 400. A probe that only ever looked at status would miss it.

**`columns-to-export`'s recorded reasoning changes but its conclusion holds.**
`hasSpecDefault` keeps the zero-value guard on that parameter — omitting it
rather than sending `""` — on the grounds that omitting and sending a valid list
both answered 400 while `columns-to-export=` answered 500. The first half of
that was the missing `Accept`, not the parameter. With `Accept` set, omitting is
a **400** because the server applies no default despite the spec declaring a
nine-column one, and sending empty is still a **500**. Omitting still beats
sending empty, so the mechanism is unchanged; only the evidence is.

`assertPatchExportReport` now exports under both media types, asserts the
delimiter differs, and **asserts** both refusals rather than tolerating them —
the no-`Accept` 400 especially, so nobody drops the argument again. Verified
against a freshly seeded config (id 487) with a zero-row report: both exports
returned 21 bytes.

Report upstream: the spec should declare `enum: [text/csv, text/tab]` on the
parameter and mark it required, and `columns-to-export`'s declared default is
not applied.

### `Accept-Language` is accepted and inert (2026-09-09)

`GET` and `PATCH /pro/v3/account-preferences` each declare an `in: header`
`Accept-Language` — "Locale to be used" — that the SDK could not send until the
generator learned header parameters. It is now reachable and changes nothing
observable.

Probed with `fr-FR`, `de-DE`, `ja-JP` and a bogus `xx-ZZ`: every response is
byte-identical to the header-free one, `"language": "en"` throughout. A PATCH
with a deliberately invalid `resultsPerPage` returns the same untranslated
Jackson message with and without the header:

```
"description" : "Cannot deserialize value of type `java.lang.Integer` from String \"not-a-number\": not a valid `java.lang.Integer` value"
```

The response carries no prose to localise, so there may be nothing for the
header to do here. The acceptance test pins **reachability**, not inertness — an
assertion that the bodies match would fail the day Jamf starts honouring it,
which is the wrong way round — but it does require a bogus locale to stay
accepted, since a rejection would mean the header had started being validated.

### v2121 restored `GET /v1/mdm/commands`, and it has two wire laws the spec does not state (2026-09-09)

v2121 is the second restoration of a v1942 withdrawal (`GET /v3/computers-inventory`
was the first, at v2082). `jpapi` goes 700 → 701 operations, zero schemas added
or changed — `MdmCommand` never left the spec — and the recovered `config.json`
entry is the pre-v1942 one verbatim, so this is a revert rather than a
re-derivation.

It is a two-parameter point lookup, not a paginated list, so it is not reachable
through `ListMdmCommandsV2` and needed its own method and its own coverage.
Probed on the EU environment `<jsc-tenant-b>` with `GET /pro/v1/jamf-pro-version` at
200 and a bogus `/pro/v1/…` path returning the unrouted `403 BAD_PERMISSIONS` as
controls in the same invocation:

| request | status | body |
|---|---|---|
| `?uuids=<real>` | **200** | the one command, as `[{…}]` — a bare array, matching the spec |
| `?client-management-id=<real>` | **200** | every command for that client (136 on this tenant) |
| `?uuids=<bogus>` / `?client-management-id=<bogus>` | **200** | `[ ]` |
| neither parameter | **400** | `{"httpStatus":400,"errors":[]}` — deterministic 2/2 |
| **both** parameters | **500** | `{"httpStatus":500,"errors":[]}` — deterministic 2/2 |
| 41 `uuids` | **414** | `INVALID_SIZE` / "This lookup is limited to 40 or fewer UUIDs." |

**Two things to report upstream.** The spec marks both parameters optional while
the server refuses a request with neither, and both bodies carry an **empty
`errors` array** so there is no attribution to work from. And the spec's own
wording — "Choose one of two parameters, but not both" — describes a constraint
the server implements as a **500**, not the 400 it should be.
`TestAcceptance_Pro_MdmUpdates_ListMdmCommandsV1` asserts the 500 rather than
skipping on it, so the test fails the day it is fixed;
`skipOnServerError` would have made the fix invisible, which is the same mistake
`GET /patches/name/{name}` taught.

**The generator's comma-joined `[]string` is correct here even though the spec
says `explode: true`.** `uuids=a,b` and `uuids=a&uuids=b` return the identical
two rows, so the generated `strings.Join(uuids, ",")` needs no override.

The endpoint still sends `Deprecation: date="Mon, 16 Oct 2023 00:00:00 GMT"`,
which the transport logs.

### `GET /v2/mdm/commands` needs a filter, ignores an unknown field, and 500s on a bad value (2026-09-14)

The v1 point lookup above had been probed; the v2 paginated list had not, beyond
its pagination. Probed on the EU environment tenant at Jamf Pro **11.32.0**, with
`GET /pro/v1/jamf-pro-version` → 200 as the control in the same invocation.

**All three defects reproduce on the Jamf Pro API directly, so none of them is
the gateway's.** The same matrix run against a standalone instance
(`/api/v2/mdm/commands`, no platform gateway in the path, its own
`/v1/jamf-pro-version` as the control) gives the identical answers on different
data: no filter → 400, `notAField` and `commandType` both → the unfiltered total
of 731, a real `command==` filter → 241, malformed uuid → 500,
out-of-vocabulary status → 500. Two independent instances, one gatewayed and one
not, so **report these to the Jamf Pro API team rather than the gateway team** —
and note the technique, since a defect that survives the direct path is the only
kind you can attribute to the service itself.

| `filter` | status | `totalCount` |
|---|---|---|
| *absent* (with or without valid `page`, `page-size`, `sort`) | **400** | `{"httpStatus":400,"errors":[]}` — deterministic 2/2 |
| `status=="Pending"` | 200 | 86 |
| `status=="Acknowledged"` | 200 | 604 |
| `command=="INSTALL_PROFILE"` | 200 | 59 |
| `command=="DECLARATIVE_MANAGEMENT"` | 200 | 185 |
| `commandType=="DECLARATIVE_MANAGEMENT"` | **200** | **690 — the unfiltered total** |
| `commandType=="TOTAL_NONSENSE"` | **200** | **690** |
| `notAField=="x"` | **200** | **690** |
| `active==true` | 200 | 690 |
| `uuid==00000000-0000-0000-0000-000000000000` | 200 | 0 |
| `clientManagementId==00000000-0000-0000-0000-000000000000` | 200 | 0 |
| `uuid=="nope"` | **500** | `{"httpStatus":500,"errors":[]}` |
| `status=="NotAStatus"` | **500** | `{"httpStatus":500,"errors":[]}` |

**Three things to report upstream, and the middle one returns wrong data
silently.**

**`filter` is mandatory and declared `required: false`.** Upstream states the
requirement only in the parameter's own prose — "All url must contain minimum one
filter field" — so nothing structural carries it and `ListMdmCommandsV2` takes an
optional `*string` for something without which the call can never succeed. Same
unexpressed-requirement shape as `ListAuditEvents` needing `since` plus one of
four, and worth the same treatment in the method godoc.

**An unrecognised filter field is silently ignored and the whole collection comes
back.** This is the one to press: `commandType` is not in the filter vocabulary —
the field is `command` — but `commandType` is exactly what the *response* calls
it, so it is the name a caller reaching for the obvious thing will write. It
answers 200 with all 690 rows, identically to outright nonsense, so a misspelled
field is indistinguishable from a filter that matched everything. There is no
error at any layer and the caller's own paging walks the wrong set to completion.
A 400 naming the field would be correct; the spec does enumerate the legal ones
(`uuid`, `clientManagementId`, `command`, `status`, `clientType`, `dateSent`,
`validAfter`, `dateCompleted`, `profileId`, `profileIdentifier`, `active`).

**A malformed *value* is a 500, not a 400.** An unparseable UUID and a status
outside the vocabulary both 500, while a well-formed UUID that matches nothing
correctly answers 200 with `totalCount: 0` — so it is value parsing that faults,
not the lookup. As on v1, every 400 and 500 here carries an **empty `errors`
array**, so a caller has nothing to attribute the refusal to.

`TestAcceptance_Pro_MdmCommandsV2FilterIsMandatory`,
`…V2IgnoresAnUnknownFilterField` and `…V2FaultsOnAMalformedFilterValue` assert
all three, each with its control in the same test, so every one fails the day it
is fixed. The middle one is the awkward one to pin, because the defect's symptom
is a **success**: it compares two *different* nonsense filters, which must return
the identical count if both are being discarded, against a real filter returning
fewer — equal counts are the evidence, and the real filter proves filtering works
on that tenant's data at all. It skips rather than passes when the tenant's data
cannot tell the two apart.

**`POST` is not allowed, and this is not the publishing filter hiding it.**
`/v2/mdm/commands` declares `GET` alone in `external`, `internal/stage` **and**
`internal/dev`, and the gateway agrees: `POST`, `PUT`, `PATCH` and `DELETE` all
answer the unrouted `403 BAD_PERMISSIONS` with no `Allow` header, against `GET`
on the same path at 200 and a bogus path in the same namespace also 403 in the
same invocation. The only MDM writes any spec declares are
`POST /v2/mdm/blank-push` and `POST /v1/mdm/renew-profile`.

**v1 is unchanged at 11.32.0.** Re-probed in the same session: neither parameter
→ 400 with an empty `errors` array, **both** → 500 deterministic 2/2, a single
parameter → 200, and the `Deprecation: date="Mon, 16 Oct 2023 00:00:00 GMT"`
header still sent. So `TestAcceptance_Pro_MdmUpdates_ListMdmCommandsV1`'s
assertion of the 500 is still the correct pin.

### v2154's three new `jpapi` operations are published and unrouted (2026-09-10)

GitOps v2154 / Jamf Pro API 11.32.0 adds three operations, and the gateway
routes none of them. Probed under environment scope against
`eu.api.jamfcloud.com`, with `GET /pro/v1/jamf-pro-version` at **200**
(`11.31.1-t1787060595569`) and a bogus path in the same namespace at
**403 `BAD_PERMISSIONS`** as controls in the same invocation, and every 403
reproduced on a second round:

| operation | result |
|---|---|
| `DELETE /pro/v1/notifications` | 403 `BAD_PERMISSIONS` (2/2) |
| `GET /pro/v3/sso/oidc-broker-config` | 403 `BAD_PERMISSIONS` (2/2) |
| `PUT /pro/v3/sso/oidc-broker-config` | 403 `BAD_PERMISSIONS` (2/2) |

**The credential is short of neither capability, which is what makes this a
routing gap rather than a grant.** `GET /pro/v3/sso/dependencies` — the same
`sso-settings:read` — answers **200** (`{"dependencies": []}`), and the routed
item-level `DELETE /pro/v1/notifications/PATCH_UPDATE/999999999` — the same
`dismiss-notifications:execute` — answers **204**. Both sibling probes ran in
the same invocation as the refusals. So the two-path form of the classification
is decisive here and a second credential was not needed: the same token passes
the capability check on a neighbouring path.

**The gateway's authorization policy explains it and the fix is in flight.**
Its `main` carries no allow rule for any of the three. The Pro
dismiss-notifications policy matches only
`["api","pro","v1","notifications",type,id]`, and the Pro SSO-settings policy
has a rule for every other `/v3/sso/*` sibling (`dependencies`, `disable`,
`history`, `metadata/download`) but not `oidc-broker-config`. A policy change
opened 2026-09-10 adds exactly those three and states the same reading in its
own body — "without these rules the endpoints publish in docs but 403 for every
caller". So this is a known gap awaiting a merge and a bundle deploy, not a
disagreement.

All three are whitelisted anyway, per the house rule that a published operation
is generated and its refusal pinned.
`TestAcceptance_Pro_DismissAllNotificationsUnroutedAtGateway` and
`TestAcceptance_Pro_SsoOidcBrokerConfigUnroutedAtGateway` each fail the day the
rule lands, and each names the real coverage to write in its place.

**Resolved 2026-09-19 in the other direction for two of the three: v2267
WITHDREW both `oidc-broker-config` operations rather than routing them.** The
policy change never merged — `git grep oidc-broker origin/main` in the
authorization-policies repo returns nothing as of 2026-09-19 — and the spec
moved instead. The withdrawal is a genuine source removal, not the v1942
publishing filter: the pair is absent from `external/`, `internal/stage` **and**
`internal/dev` (whose `jpapi` goes 814 → 812 operations, and which has carried
every filtered operation in every previous build), and from the same bundle's
`_permissions/routes.yaml`, whose entire delta is those two paths — each
appearing twice, which is the dual-scope duplication defect already reported.

Re-confirmed unrouted at v2267 before the withdrawal was taken, on an
**11.32.0** tenant (`eu.api.jamfcloud.com`, environment scope, 2026-09-19):

| request | result |
|---|---|
| `GET /pro/v1/jamf-pro-version` | **200** `{"version":"11.32.0-t1787580540993"}` (control) |
| `GET /pro/v3/sso/dependencies` | **200**, one real dependency — same `sso-settings:read` (control) |
| `GET /pro/v3/sso/oidc-broker-config` | **403 `BAD_PERMISSIONS`**, 2/2 |
| `GET /pro/v3/sso/zzz-bogus-control` | **403 `BAD_PERMISSIONS`** (unrouted control) |

So removing them cost no reachable capability — nothing could call them on any
credential, and no downstream consumer referenced either method or the
`OidcBrokerConfig*` types (checked across `terraform-provider-jamfplatform`,
`terraform-provider-jamfplatform-internal` and `jamf-cli-internal`).
`GetSsoOidcBrokerConfigV3`, `UpdateSsoOidcBrokerConfigV3`, their two
`methodNotes` and the two tests that pinned them are all gone; the
`methodNotes` entries **failed generation** with "methodNotes names no emitted
method" the moment the whitelist entries went, which is the self-expiring
repair working as designed.

**`DELETE /v1/notifications` survives the spec and is still unrouted.** The
policy's only `/v1/notifications` rules on `origin/main` remain `GET` on the
collection (`jamf_pro_m2m_only.rego`) and `DELETE` on `{type}/{id}`
(`jamf_pro_dismiss_notifications.rego`). It was deliberately **not** re-probed:
the call dismisses every dismissible notification on the shared tenant
irreversibly and a pin has to issue the request before it can read the refusal,
so the policy repo is the safe oracle here and
`TestAcceptance_Pro_DismissAllNotificationsUnroutedAtGateway` stays behind
`JAMFPLATFORM_ACC_PRO_NOTIFICATIONS_WRITE_OK`.

### `GET /patches/name/{name}` still 500s for a freshly seeded title (2026-09-19)

The unconditional 500 first recorded at v2082 holds at v2267, and the reason
this is being re-recorded is that **the pin asserting it had not been running.**
`TestAcceptance_Classic_PatchByName` took its name from `ListPatches` and
skipped when the list was empty, so on an environment-scoped tenant with no
patch software titles configured it skipped every run — and a skipping test can
never report a fix. The fixture is mintable, so the test now mints it:

```
seeded patch software title "010 Editor" (nameId=518) as configuration id=25
GET /proclassic/patches/name/010%20Editor → 500
  "The server encountered an unexpected condition which prevented it from
   fulfilling the request"
```

`GET /proclassic/patchsoftwaretitles` listed the seeded title in the same run
and read back empty after cleanup, so the title genuinely existed when the
by-name read 500ed. That closes the last reading of this defect as
state-dependent: it is unconditional, and it is the endpoint.

One caution recorded in the test rather than left to a reader: the `PUT` is a
**full replacement**, so the day it starts routing, a replacement test must read
the current configuration first. The unrouted probe sends the spec's six
required fields with `enabled: false` and a throwaway client id precisely so an
unexpected success is loud rather than a silent partial write.

**A wire fact that came out of the sibling control**: the routed
`DELETE /pro/v1/notifications/{type}/{id}` answers **204 for a notification that
does not exist** — a bogus type and id both — so `DeleteNotificationV1` cannot
distinguish "dismissed" from "was never there".

### v2154's `AccountPreferencesV6.showDirectoryGroupUuidColumn`: rejected on 11.31.1, live on 11.32.0 (2026-09-10, resolved 2026-09-11)

**A shipped break for the duration of the ingest, resolved by the server
catching up a day later.** The property is new at v2154 and the spec adds it to
`AccountPreferencesV6`'s `required` list, which makes the generated field a
non-pointer `bool` with no `omitempty` — so *every* `UpdateAccountPreferencesV3`
call sends the key.

**On 11.31.1 the server has no such field.** Probed under environment scope,
control in the same invocation:

- `GET /pro/v3/account-preferences` → **200**, 26 keys, and
  `showDirectoryGroupUuidColumn` **absent entirely**. Not null-valued; the DTO
  does not carry it.
- `PATCH /pro/v3/account-preferences` with the GET's own body plus that one key
  → **400**:

  ```
  [INVALID_CONTENT] Unrecognized field "showDirectoryGroupUuidColumn"
  (class com.jamfsoftware.useraccounts.web.dto.AccountPreferencesDtoV6),
  not marked as ignorable
  ```

  The same body **without** the key answers 2xx, which is the control isolating
  the field as the cause. Re-confirmed 2026-09-11, so this is the standing
  behaviour of an 11.31 tenant and not a transient.

**On 11.32.0 it is fully live.** Probed 2026-09-11 under tenant scope on
`5c4425d9-…`, with `GET /pro/v1/jamf-pro-version` → `11.32.0-t1787580540993` as
the control in the same invocation:

- `GET /pro/v3/account-preferences` → **200**, **27 keys**, the field present as
  `false`.
- `PATCH` setting it → **204**, and the value **reads back**: `false → true`,
  then `true → false`, each confirmed by a re-read. Asserting the read-back
  matters — this server accepts and silently ignores plenty of input, and a bare
  204 would have passed against that.
- `PATCH` **omitting** the key → 204 with the field unchanged, so this operation
  merges rather than replaces.

**Two other wire laws came out of the same probe, neither in the spec.**

- **The PATCH is atomic.** A 12-key body carrying one invalid value
  (`configProfilesSortingMethod: "BY_TYPE"`) was rejected whole — `400
  INVALID_CONTENT`, `field: configProfilesSortingMethod` — and **none of the
  other 11 valid values applied**, verified by read-back. So a partial write is
  not a failure mode here.
- **`configProfilesSortingMethod` has an undeclared enum.** The spec types it a
  bare `string` with no `enum` and no description; the server enforces
  `ALPHABETICALLY` / `STANDARD` and names both in the error. `dateFormat`,
  `timezone` and `resultsPerPage` are likewise bare and unconstrained in the
  spec. Report upstream; candidates for `enumAdditions` if the constants are
  wanted.

**The removal is gone and the coverage is version-gated.** `propertyRemovals`,
the `AccountPreferencesV6` docNote and the limitation test are all deleted.
`TestAcceptance_Pro_AccountPreferencesShowDirectoryGroupUuidColumn` branches on
`proServerAtLeast(t, c, 11, 32)`: at or past 11.32 it round-trips the field,
below it asserts the absence and the refusal. **Both halves are assertions and
both were run against real tenants on 2026-09-11**; the pre-11.32 branch fails
the day its tenant rolls forward, which is the notification to delete it.

**Self-expiry belonged in the acceptance suite rather than in config, and this is
the worked example.** `propertyRemovals` panics when the *spec* stops declaring
the path — the wrong trigger, because the event to wait for was the *server*
catching up, which no config mechanism can observe. The test was the only thing
that could see it, and it is what fired.

**Following the spec costs pre-11.32 callers this method, deliberately.** No
config key forces a declared-required property optional, and inventing one for a
niche per-credential preferences write was not justified: nothing in
`terraform-provider-jamfplatform` calls `AccountPreferences`, so the blast radius
is the SDK's own method.

**Unrelated but discovered alongside: these preferences are per-account and
invisible to a browsing admin.** Setting 12 of them through the API and then
reading the Jamf Pro UI as a human showed the UI's own values, because the UI is
session-cookie scoped to the signed-in user while the API writes the M2M
credential's own row. So `UpdateAccountPreferencesV3` cannot be verified through
the interface, and its practical value to a consumer is close to nil.

**The removal also exposed a latent generator bug.** `applyPropertyRemovals`
deleted the property and left its name in the parent's `required` list, so
`api/pro_api.json` would have published a schema requiring a property it does
not declare — an invalid spec handed to consumers. It now prunes `required` too,
pinned by `TestApplyPropertyRemovalsAlsoDropsTheRequiredEntry`. There was no
test for that function at all before this.

### `GET /v1/dss-declarations/{declarationId}` is routed now, and broken for every identifier (2026-09-11)

Recorded here since 2026-08-31 as **unrouted at the gateway** — 403
`BAD_PERMISSIONS`, the compact gateway form. It has moved layers. Probed
2026-09-11 under environment scope on `eu`, six times across three identifier
shapes, with two controls in the same invocation:

```
control  GET /pro/v1/jamf-pro-version                        -> 200  {"version":"11.31.1-…"}
control  GET /pro/v1/zzz-not-a-real-endpoint                 -> 403  compact {"errors":[{"code":"BAD_PERMISSIONS"…
         GET /pro/v1/dss-declarations/00000000-…-000000000000             -> 500  (3/3)
         GET /pro/v1/dss-declarations/not-a-uuid                          -> 500
         GET /pro/v1/dss-declarations/Blueprint_25859abd-…_s1_c1_sys_act1  -> 500  (2/2)

every 500 byte-identical:
{
  "httpStatus" : 500,
  "errors" : [ ]
}
```

The body is **pretty-printed**, which is Jamf Pro's format and not the
gateway's — the discriminator recorded above. So the gateway routes the path and
the service behind it faults.

**The identifier is not the cause.** The last probe uses a live declaration
identifier taken from `GET /ddm/report/v1/devices/{id}/declarations?filter=active==true`,
and `GET /ddm/report/v1/declarations/{that identifier}/devices` answers **200
with 3 devices** in the same invocation. So a real, resolvable declaration gets
the same empty-`errors` 500 as a nonexistent one: the endpoint is
unconditionally broken, exactly like `GET /proclassic/patches/name/{name}`.
Report upstream.

**The pin was skipping past this, and that is the lesson.**
`TestAcceptance_Pro_DssDeclarationsUnroutedAtGateway` called
`skipOnServerError` before its `gatewayUnrouted` check, so from the day the
routing landed it reported SKIP rather than a changed refusal — the failure mode
CLAUDE.md names, of applying the transient-5xx convention to a permanent one.
Renamed `TestAcceptance_Pro_DssDeclarationsBrokenForEveryIdentifier`, it now
asserts the 500, and fails both when the endpoint starts working and if it
returns to `BAD_PERMISSIONS` (which would be an un-routing, a different
regression with a different owner).

### Self Service categories: `display_in` is what stores them, and only the mobile profile hides it (2026-09-07)

All six Classic resources carrying a `self_service.self_service_categories`
block were probed on Jamf Pro 11.31.1 with an EU tenant, raw XML, each write
carrying `feature_on_main_page` as an in-request control so a write that did
not land could not be misread as the server discarding the category.

**The law is identical on all six.** A `<category>` inside
`<self_service_categories>` persists only when it carries
`<display_in>true</display_in>`:

| sent | stored |
|---|---|
| `<id>` alone | discarded |
| `<id>` + `<name>` | discarded |
| `<id>` + `<feature_in>true` | discarded |
| `<id>` + `<display_in>true` | **persisted** |
| `<id>` + `<display_in>true` + `<feature_in>true` | **persisted** |
| `<id>` + `<display_in>false` | discarded |

So `display_in=false` is a deletion gesture rather than a stored value, and
`feature_in` on its own does nothing — it is only meaningful alongside
`display_in`.

**The read is where they differ, and the difference is the finding.**

| resource | `display_in` echoed on read | `feature_in` stored |
|---|---|---|
| `mobile_device_configuration_profile` | **NO** | no |
| `mobile_device_application` | yes | no |
| `os_x_configuration_profile` | yes | yes (default `false`) |
| `policy` | yes | yes (default `false`) |
| `ebook` | yes | yes (default `false`) |
| `mac_application` | yes | yes (default `false`) |

`mobile_device_configuration_profile` is the only one of the six that hides
`display_in` from the read, so it is the only one no client can drift-detect.
**Report upstream**: the resource whose spec omitted the property — it `$ref`ed
the shared `category` schema (`{id, name, priority}`), which is what left the
generated element type unable to express the write at all — is also the one
whose read surface conceals it. The two halves compound: a caller could neither
send the field nor observe that it was missing.

`feature_in` is a **per-resource capability, not a field the server ignores
everywhere**: both mobile resources store none, the four macOS/ebook ones store
and echo it. That is why the mobile profile's generated item type carries
`id`, `name` and `display_in` only, and `mobile_device_application`'s spec
independently agrees by declaring no `feature_in` at that position.

**Fixture trap.** `mobile_device_application` with `internal_app=true` is
creatable *without* `general.os_type`, and then **every** subsequent PUT —
including one touching nothing but `self_service` — answers `409 "Os type is
required for in-house app. Possible values: iOS, tvOS."` The first probe pass
read as "this resource refuses category writes"; it was the fixture. Setting
`os_type` once clears it, and a create carrying the categories in the POST body
works regardless.

**Incidental, no SDK action.** The mobile profile's POST/PUT root element is
`<configuration_profile>`, not `<mobile_device_configuration_profile>`; the
generated `MarshalXML` already emits it.

### v2082's scope migration: the specs moved, the gateway mostly did not (2026-09-04)

v2082 set a scope level on every spec that had one wrong
(three upstream spec changes). Six Platform specs went tenant →
**environment only** — `x-scope-types: [environment]`, `X-Environment-Id`
`required: true`, and `X-Tenant-Id` deleted from `components.parameters`
outright. `jpapi`, `capi` and all six Security Cloud specs went tenant →
**tenant and environment**, both headers `required: false`.

The gateway has not followed on the withdrawal half. Probed with a tenant
credential, `GET /pro/v1/jamf-pro-version` → 200 as the control in the same
invocation, and `GET /blueprints/v1/bogus-control-xyz` → `403 BAD_PERMISSIONS`
as the unrouted control:

| namespace | spec at v2082 | tenant credential | reading |
|---|---|---|---|
| `devices` | environment only | **200**, 13 devices | tenant still served |
| `device-groups` | environment only | **200**, 53 groups | tenant still served |
| `ddm/report` | environment only | **400** `filter` required (`Unable to parse RSQL filter`) | past the gateway |
| `device-actions` | environment only | **404** `NOT_FOUND` on `id` | past the gateway |
| `blueprints` | environment only | `403 BAD_PERMISSIONS` | unclassified — see below |
| `compliance-benchmarks` | environment only | `403 BAD_PERMISSIONS` | unclassified — see below |

The two 403s cannot be attributed. **Classifying a 403 takes two credentials,
not two paths**, and only one tenant credential was available; a 403 that
varies by credential is a capability grant, one constant across credentials is
a missing authorization rule, and neither can be distinguished from a scope
withdrawal on a single credential. Both agree with the GA decision that
blueprints and benchmarks are environment-only, so they are recorded as
consistent-but-unproven and deliberately left out of the acceptance
assertions. `compliance-benchmarks` also answered
`500 {"error": "Upstream host lookup failed"}` **2/2** to the *environment*
credential, which is an infra fault on that environment and not a scope
answer — repeated, per the rule that a single 500 reads as "routed and merely
faulting". **Confirmed environment-specific 2026-09-09**: a *different*
environment credential (`<jsc-tenant-b>`, EU gateway) answers **200** on
`GET /compliance-benchmarks/v1/benchmarks`, with `GET /pro/v1/jamf-pro-version`
→ `11.31.1` as the control in the same invocation, and the whole benchmark
lane — `TestAcceptance_Benchmark_CreateAndDelete`,
`…_Reporting`, `TestAcceptance_ResolveBenchmark*`,
`TestAcceptance_ResolveBaseline*` — passes against it. So the 500 was an infra
fault on the one environment, not a property of the API.

Two further readings from that credential, worth keeping because they are what
a *partial* environment grant looks like: `GET /device-groups/v1/groups`
answers `403 BAD_PERMISSIONS` while `devices`, `blueprints`,
`compliance-benchmarks`, `audit` and `securitycloud` all answer 200 on the
same token — a per-capability grant gap on the credential, not a namespace
being unrouted. And `GET /declaration-reporting/v1/declarations` answers
`404 page not found`, the unrouted-*path* tell rather than the namespace's own
`403`: the declared path is not that one. Read the path out of the spec before
concluding anything from a 404.

The dual-scope half is correct. Under `X-Environment-Id`:
`GET /pro/v3/computers-inventory` → 200 (5 computers),
`GET /proclassic/patchsoftwaretitles` → 200,
`GET /securitycloud/v1/categories` → 200 (36),
`GET /securitycloud/v2/groups` → 200,
`GET /securitycloud/uem-connect/v1/connectors` → 200 (1).

**`_permissions/routes.yaml` mistypes the tenant half of every dual-scope API
as `environment`.** 6357 → 12367 lines and 18 → 26 domain blocks, with **zero**
`tenant`-typed blocks where v2056 had 16. A dual-scope spec emits two blocks
whose `routes` are byte-identical and both typed `environment`: `pro` twice at
506 routes, `proclassic` twice at 273, `securitycloud` twelve times for six
specs. The file therefore no longer distinguishes the two scopes it was
extended to describe, and a consumer asking what a tenant-scoped integration
may be granted now finds nothing at all — the same question that was already
unanswerable at v1865 for the opposite reason (`routes.yaml` typed 11 domains
`tenant` while `scopes.yaml` had no `tenant` key). Report upstream.
`scopes.yaml` is byte-identical to v2056 and still has `environment` as its
only top-level key.

**`/v3/computers-inventory` is live and matches `/v4`.**
`GET /pro/v3/computers-inventory?page-size=1&section=GENERAL` and the same
call on `/v4` returned byte-identical bodies for the same tenant
(`totalCount: 6`, first record `id=6`). The V3 endpoints still send
`Deprecation: date="Tue, 14 Jul 2026 00:00:00 GMT"`, which the transport logs
on every call — expected, and the reason `#438` restored them: the deprecation
predates the removal manifest by weeks.

**A UEM connector exists on the JSC surface again**, which unblocks a probe
recorded as impossible at v1958. `GET /securitycloud/uem-connect/v1/connectors`
→ `totalCount: 1`, id `6a17f51d35de56a42a87c520`, `JAMF_PRO`,
`connected: true`, `refreshRateMinutes: 1440` (in v1958's new enum),
`deviceUnmanagedThreshold: 0`, `uemVersion: 11.31.1`. The v1958 constraint
claims — `refreshRateMinutes` restricted to
`60, 120, 240, 480, 720, 1440` and `deviceUnmanagedThreshold` to
`0, 1, 3, 5, 7, 14`, with `0` redefined from "grace period off" to "platform
default (3 days)" — are now probeable through the sync-settings PUT, which
resolves the resource before validating fields. Not done here: it is a write
against a live connected connector, and the connector has a concurrent human
operator.

### `PUT /v1/accounts/{id}` without `siteId` clears the site (2026-10-02)

v2414's jpapi (11.33.0) documents that omitting `siteId` on an update "applies
the default of -1 and therefore clears any site already set". **It is already
true on 11.32.0** (`11.32.0-t1787580540993`), the version the EU tenant runs.
Probed with an account created at `siteId: 1`, `accessLevel: SiteAccess`,
`privilegeLevel: AUDITOR`, then updated with the GET body minus `siteId` and a
changed `realname`:

```
before {'accessLevel': 'SiteAccess', 'privilegeLevel': 'AUDITOR', 'siteId': 1}
put-no-siteId 200
after  {'accessLevel': 'SiteAccess', 'privilegeLevel': 'AUDITOR', 'siteId': -1}
delete 204 / reget 404
```

`accessLevel` stays `SiteAccess` while the site is cleared, so the server
accepts an account scoped to no site. In the SDK, `UserAccount.SiteID` is
`*int` with `omitempty`, so an update built without the current value sends no
`siteId` and descopes the account. Pinned by
`TestAcceptance_Pro_AccountUpdateWithoutSiteIDClearsSite`.

The same create without the `ldapServerId`/`distinguishedName`/`phone`/
`accountStatus`/`changePasswordOnNextLogin` sentinels still answers
`500` with `errors: []` and creates nothing, as recorded on
`TestAcceptance_Pro_AccountsV1`.

### v2414's `routes.yaml` dropped `/v1/inventory-preload`, which is still served (2026-10-02)

`_permissions/routes.yaml` lost 20 `pro` routes: every unversioned and `/v1/`
`inventory-preload` path. jpapi carried none of them (v1942 had already
withdrawn them) and dropped five schemas no operation referenced. On the wire,
`GET /pro/v1/inventory-preload` still answers 200 ×2 with the same record
`/pro/v2/inventory-preload/records` serves, against `403 BAD_PERMISSIONS` for a
bogus `/pro/v1/` path. Inert to the SDK, which does not carry v1.

### Mobile device commands: every response is flat, and the generator had dropped every request-only field (2026-10-19)

Probed on the EU test environment against a supervised, simulated iPhone, with
curl for the raw bodies and the SDK for what they decode to. Three independent
defects, one cause each, none visible to a test that only checked for an error.

**The create response is flat; the spec nests it.** Every create endpoint
answers `201` with
`<mobile_device_command><uuid>…</uuid><command>…</command><mobile_devices>
<mobile_device><id/><management_id/><status/></mobile_device></mobile_devices>
</mobile_device_command>`. The spec's `mobile_device_command` puts `uuid` and
`command` under `<general>`, so the typed result decoded the device echo and
nothing else — no UUID, the one handle a caller needs to poll. A command sent to
`/id/{a},{b}` returns one `<mobile_device>` per device. `mobile_device_command_issued`
is a `schemaCreations` entry carrying the wire shape.

**The three list reads share one flat shape the spec does not declare.**
`GET /mobiledevicecommands`, `…/command/{command}` and `…/name/{name}` all
answer `<mobile_device_commands><size/>` followed by one flat
`<mobile_device_command>` per command (`command`, `uuid`, `profile_id`,
`date_sent`, `date_sent_epoch`, `date_sent_utc`, `apns_result_status`,
`profile_udid`, then `mobile_devices` with `size` and each device's `id`,
`management_id`, `udid`, `serial_number`, `phone_number`, `wifi_mac_address`).
The spec declares the list as a bare array of items nesting a trimmed command
(no `uuid`), and declares the two filters as a *single* `mobile_device_command`.
The cost was worse than missing fields:

- the two filters decoded to a zero struct and a **nil error**
  (`XMLName.Local` was `mobile_device_commands`) — the untagged-`XMLName` trap;
- the list decoded **1 element of 453**, because `encoding/xml` appends one
  element per `Unmarshal` into a slice, and the one it kept had no UUID.

`mobile_device_commands_listed` wraps `mobile_device_command_summary`.
`GET …/uuid/{uuid}` is the one read that matches the spec — nested `<general>`,
a single device — except that its device carries `management_id`, which the spec
omits (`schemaPatches`, with a `schemaPatchesRequireAbsent` guard). A command
sent to several devices reads back through its UUID as **one device**: the
server records one command per device.

**`applyPostSymmetry` overwrote the request's `general` with the response's.**
The post-symmetry pass replaces a property both schemas declare, so
`mobile_device_command_post.general` — the only place the spec puts request
parameters — was swapped for the read sibling's `general` (UUID, timestamps,
APNs status). Eleven fields could not be sent: `wallpaper_setting`,
`wallpaper_id`, `wallpaper_content`, `passcode_lock_grace_period`,
`lost_mode_message`, `lost_mode_phone`, `lost_mode_footnote`,
`always_enforce_lost_mode`, `lost_mode_with_sound`, `disallow_proximity_setup`,
`e_sim_server_url`. `config.postSymmetryExcludes` now keeps `general`, which
costs the nine response-only fields (`ID`, `UDID`, `UUID`, `ProfileID`,
`ProfileUDID`, `ApnsResultStatus`, `DateSent*`) on the request type — a breaking
removal, and the right one.

**The `command` enum is prose.** The spec's request `command` enum is
`"Wallpaper (supervised only) (Deprecated on 2026-03-13)"` and the like; the
server takes the bare name. `schemaPatches` replaces it with a plain string, and
the path-parameter enum godoc (which no key reaches) is corrected by
`methodNotes`.

| Command | Result |
|---|---|
| `UpdateInventory`, `Wallpaper`, `EnableLostMode`, `PlayLostModeSound`, `DeviceLocation`, `RefreshCellularPlans` | `201` — the last is **absent from the spec's list** |
| `RestartDevice`, `ShutDownDevice`, `ClearPasscode`, `DisableLostMode` | `400 Invalid command` |
| `EnableDataRoaming` | `409 Unsupported command` |
| `PasscodeLockGracePeriod` | `400 Device does not support PasscodeLockGracePeriod` off a Shared iPad (untestable here) |

- **Wallpaper.** The spec's prose table calls the field `wallpaper_settings`; the
  schema and the wire both say **`wallpaper_setting`**, and the plural is
  silently ignored (`400 wallpaper_setting must be provided`). `wallpaper_id`
  **or** `wallpaper_content` is then required (`400 wallpaper_id or
  wallpaper_content must be provided`). The integer is not range-checked: `9`
  was accepted though the spec lists 1, 2 and 3. `wallpaper_id` is a Jamf Pro
  icon ID, and **it is validated**: a real icon (stock icon `1`, or one just
  uploaded) is `201`, while `2147483647`, `0` and `-1` are
  `400 Problem with mobile_device_command` (an earlier version of this note said
  it was not validated; icon `1` exists, which is why it passed). `wallpaper_content`
  is the opposite — **nothing is checked**: a base64 string that is not an
  image, a string that is not base64, the full 5.7 MB 2048×2048 PNG (a 7.6 MB
  body) and a body carrying both `wallpaper_id` and `wallpaper_content` were all
  `201`, so a bad image fails on the device, not at the API. The command is
  deprecated in the spec (2026-03-13) and still queued.
- **Icon upload (`pro.UploadIconV1`, `POST /v1/icon`).** The SDK sends the file
  untouched: the multipart `file` part was byte-identical to the source (same
  SHA-256, `Content-Type: image/png`, HTTP/1.1 chunked, no declared length —
  the framing at the time),
  verified by capturing the request body. **The server then resizes it**: a
  2048×2048, 5.7 MB RGBA PNG is stored as a 512×512, 409 KB RGBA PNG — a plain
  downscale (alpha kept; mean per-channel difference 0.44/255 against a local
  resize of the original), re-encoded, and it is the only copy: the returned
  `url` serves the same 512×512 bytes whatever `res`, `scale` or size query is
  appended, and `GET /v1/icon/download/{id}` answered `500` for every
  `res`/`scale` tried. The `url` is content-addressed, so identical uploads
  share it, but **each upload still mints a new icon ID** (5227, 5235 and 5236 for
  one file), and there is no way to delete one. Whether a Wallpaper command
  sent with `wallpaper_content` is resized the same way is not observable
  through the API.
- **Several devices in one command.** The body form takes any number of
  `<mobile_device>` elements (two and three tried): `201`, one UUID, every device
  echoed. It is all-or-nothing — one unknown ID among valid ones is
  `400 Unable to match mobile_device` and nothing is queued. **A body that names
  devices overrides the IDs in the URL** (devices `152` in the body sent to
  `/id/154` targeted `152` alone), and a body *without* devices on
  `…/command/Wallpaper/id/{a},{b}` is `400 Command may be pending, or device may
  not be capable` even for one device that works through the body, so the URL ID
  list reaches several devices only for a command with no parameters
  (`UpdateInventory` to two devices: `201`). The spec declares a single
  `<mobile_device>`; `mobile_device_command_post.mobile_devices` is therefore
  replaced by `schemaPatches` (excluded from post-symmetry) with a slice.
- **Lost mode.** `EnableLostMode` with neither message nor phone is
  `400 Either phone number or Lost Mode message must be entered`; either alone is
  `201`. The server does not echo the fields, and it **deduplicates identical
  pending commands per device** into the first one's UUID — three
  `EnableLostMode` bodies with different fields returned one UUID, and
  `UpdateInventory` through four endpoints returned one — so a field's arrival
  is provable only through a validation refusal. `PlayLostModeSound` is
  recorded as `PLAY_LOST_MODE_SOUND`.
- **Nothing turns lost mode off.** `DisableLostMode` is not a command the server
  knows, so a fixture that has been through `EnableLostMode` stays in it.

**The two parameterised paths are unrouted at the gateway.**
`…/command/{command}/{parameter}/id/{id_list}` and
`…/command/{command}/{parameter}/{version}/id/{id_list}` answer
`403 BAD_PERMISSIONS` for every command tried, identically to a nonsense path in
the same namespace (control in the same invocation). The 4-segment form is
routed for `DeviceName` alone, which the service then refuses as `Invalid
command`. No command has been seen to succeed through either, so both methods
return the same type as the rest and their tests pin the refusal.

Pinned by `TestAcceptance_Classic_MobileDeviceCommand*` (create variants, reads,
wallpaper, lost-mode fields, unrouted parameter forms), all behind
`JAMFPLATFORM_ACC_CLASSIC_MOBILE_COMMANDS_WRITE_OK` — lost mode additionally
behind `JAMFPLATFORM_ACC_CLASSIC_LOST_MODE_OK` — and acting only on the devices
named in `JAMFPLATFORM_ACC_CLASSIC_MOBILE_DEVICE_IDS`. Report upstream: the
response shapes, the `wallpaper_settings` prose, the prose-annotated `command`
enum, `RefreshCellularPlans` missing from it, and the unrouted parameter forms.

### Computer commands: a third flat shape, a vocabulary the spec misstates, and a list form the SDK cannot send (2026-10-19)

Probed on the EU test environment against two simulated computers
(`{computer-a}`, `{computer-b}`), with curl for raw bodies and the SDK for what
they decode to. The same defect class as the mobile device commands above, with
different shapes, and one finding the mobile fix did not have.

**The create response is flat and per-computer.** Both creates answer `201`
with `<computer_command><command><name/><command_uuid/><computer_id/></command>
…</computer_command>`, **one `<command>` per computer, each with its own UUID**.
Mobile answers one UUID for N devices; computers answer N. The spec declares no
body and config pointed both operations at `computer_command` (`general` +
`computers`), which decodes to an empty struct, so a caller got no UUID.
`computer_command_issued` is a `schemaCreations` entry carrying the wire shape.
An identical pending command for one computer is deduplicated: the repeat
returns the earlier UUID.

**Four read shapes against one declared type.**

| Read | Wire | Spec |
|---|---|---|
| `…/uuid/{uuid}` | nested `<general>` + `<computers><size/><computer>` with `id`, `management_id`, `udid`, `serial_number` | matches, except `management_id` (added by `schemaPatches`, guarded by `schemaPatchesRequireAbsent`) |
| `…/name/{name}`, `GET …` | `<computer_commands><size/>` + one flat `<computer_command>` per command (`command`, `uuid`, `profile_id`, `date_sent*`, `apns_result_status`, `profile_udid`, `computers` → `size` + `computer{id,management_id,udid,ip_address,users}`) | list: bare array of nested items; name: a single command |
| `…/status/{uuid}` | `<computer_command><uuid/><command/><status>Pending</status></computer_command>` | no schema declares `status` |
| `…/command/{command}` | **`200` with only `<?xml version="1.0" encoding="UTF-8"?>`** | `computer_command` |

The name filter decoded to a zero struct and a **nil error**, and the list to 1
element of 601. `computer_commands_listed` wraps `computer_command_summary`;
`computer_command_status` carries the poll. An unknown name is `404`; an unknown
UUID is **`500`** on the by-UUID read and **`200` with `Canceled`** on the status
read, so a mistyped UUID polls as cancelled. `Pending` is what a queued command
reads while no device acknowledges.

**`GET …/command/{command}` is a server fault, not a typing one.** It answered
the 38-byte declaration for `EnableRemoteDesktop`, `DeviceInformation` (hundreds
on the tenant) and a nonsense name alike, on repeated probes. The by-name read
carries the same commands and answers them. The type is left alone and
`methodNotes` points at `GetComputerCommandByName`.

**The request lost `user_name` and could not name several computers.**
`computer_command_post.general` was replaced by the response's `general`
(post-symmetry, as with mobile), dropping `user_name`; `UnlockUserAccount`
without it is `400 user_name required for UnlockUserAccount`, with it in the
**body** `201`. A `user_name` body with no `<computers>` on the path-id form is
`400 Invalid command or device list`. The spec's single `<computer>` also
could not express the several the server takes: two `<computer>` elements
queued two commands. `postSymmetryExcludes` keeps `general`, and `schemaPatches`
makes `computers.computer` a slice (and `general.command` a plain string).

**Targeting.** A body naming computers **overrides** the IDs in the URL
(`/id/{computer-b}` with a body naming `{computer-a}` queued for `{computer-a}`
only). One unknown ID in a list is `400 Unable to match computer` and nothing is
queued for the others.

**The URL ID list is unreachable through the SDK.** The server takes
`…/id/{computer-b},{computer-a}` (literal comma: two commands, `201`) and
refuses `…/id/{computer-b}%2C{computer-a}` with `400 Unable to match computer`.
Generated methods apply `url.PathEscape`, which encodes the comma, so
`IssueComputerCommandByID` with a list always fails. Several computers go
through the body. The same template serves every `id_list` parameter, and the
mobile form is affected the same way: `POST …/mobiledevicecommands/command/UpdateInventory/id/{device-a},{device-b}`
answers `201` for both devices, the `%2C` form answers
`400 Unable to match mobile_device`, and `…/id/{device-a}` alone (the control,
same invocation) answers `201`. `TestAcceptance_Classic_ComputerCommandCreateVariants`
and `TestAcceptance_Classic_MobileDeviceCommandMultipleDevices` pin it. Fixing it is a generator mechanism (leave a named path parameter's
commas literal), not done here.

**The vocabulary is not the spec's.** The spec's enum carries prose
(`EnableRemoteDesktop (macOS 10.14.4 and later)`,
`UnlockUserAccount(deprecated on 2025-07-07)`); the server refuses it (`500`)
and takes the bare name, case-insensitively. The ID is **not** always resolved
before the command: an **unknown name is `500` before the ID is looked at**,
while a **recognised name with a missing ID is `400 Unable to match computer`**.
A missing ID is therefore a safe vocabulary probe — nothing is queued either way.

| Result via `…/command/{name}/id/{id}` | Names |
|---|---|
| `201` | `EnableRemoteDesktop`, `DisableRemoteDesktop`, `UnlockUserAccount` (with `user_name`) |
| `400 No command was queued for computer N` | `BlankPush`, `RestartDevice`, `DeviceLock`, `SettingsEnableBluetooth`, `SettingsDisableBluetooth`, `ScheduleOSUpdate` |
| recognised (`400 Unable to match computer` for a missing ID), **not sent to a real computer** | `ShutDownDevice`, `EraseDevice`, `DeleteUser`, `UnmanageDevice` |
| `500 INTERNAL_SERVER_ERROR`, deterministic | everything else tried: `ProfileList`, `CertificateList`, `DeviceInformation`, `InstalledApplicationList`, `SecurityInfo`, `UpdateInventory`, `ClearPasscode`, `InstallProfile`, `RemoveProfile`, `EnableLostMode`, a nonsense name |

The tenant's 601-command list holds `DeviceInformation`, `DeclarativeManagement`,
`ProfileList`, `InstalledApplicationList`, `CertificateList`,
`ContentCachingInformation`, `SecurityInfo`, `Settings`, `InstallProfile` and the
three queueable commands: the server issues those itself and refuses them here.
Whether `No command was queued` is the simulated computer's capability or the
command's name cannot be separated from here; only the three `201` names are
claimed valid.

**`computer_post.general` carries five spurious fields.** `managed`, `username`,
`model`, `department` and `building` are declared on the post schema and absent
from the wire's computer `general`. A create naming all five (record created,
read back, deleted) kept none of them: `username` of a sibling `<location>`
survived, the `general` ones did not, and `general.managed` stayed `false`
(`managed` lives under `remote_management`, and a `PUT` there sets it). Left
alone. The same diff flags `ldap_server_post.connection.connection_is_used_for`
and `mobile_device_invitation_post.{require_login,allow_multiple_uses}`; the
last survives on the generated type through a merge, the LDAP one is not
emitted. Neither probed.

### LDAP `certificate_used` is sent, order-sensitive, and read back as a nested element (2026-10-19)

`ldap_server_post.connection.certificate_used` is declared on the post schema
only, so post-symmetry replaced the whole `connection` block with the read
sibling's and the field could not be sent. It is a real write field: a server
created with it lists the certificate in `certificates_used` as
`<certificate><configuration_name>{server name}</configuration_name><issuer>CN=…</issuer></certificate>`,
accepted as base64 DER or PEM. The spec types `certificates_used` as a string, so
the generated field decoded the nested element to nothing.

**The server applies the certificate only if `certificate_used` comes after the
connection's other fields, and ignores it silently otherwise** — `201`, an empty
`<certificates_used/>`, no error. Same body, same certificate, three element
orders: name first then the certificate, and the SDK's alphabetical order
(certificate before hostname and name), stored nothing; the certificate last
stored it. The configuration is named after the server, which suggests the cause.
`config.fieldOrder` pins `ldap_server_post_connection` with the certificate last.
`connection_is_used_for` (also post-only in the spec) was accepted without effect
visible in the read and is left unmodelled.

The `computer_post.general` fields the audit flagged (`managed`, `username`,
`model`, `department`, `building`) do not exist on the wire's computer
`general`: `managed` lives under `remote_management`, and the others are not in
`general` at all, so replacing the post block with the read sibling's is not
losing a write field there. Not probed on a write.

### The gateway-bypass technique

When a gateway 403 blocks verification, separate "Jamf Pro can't do this" from
"the gateway won't forward it": provision an all-privileges API role + client
*through* the gateway, read the instance host from `jamf-pro-server-url`, then
authenticate directly at `POST https://<instance-host>/api/oauth/token` and call
the **tenant-less** Pro paths (`/api/v2/environment-type`, not
`/api/pro/v2/...`). This proved all three 11.31 endpoints worked in Jamf Pro
while the gateway refused them.

**This technique is now broken** and cannot be restored from the SDK: it depended
on `POST /v1/api-roles` + `api-integrations`, both withdrawn. Mint the credential
in Jamf Account instead.

### Resolved: the edge WAF blocked every multipart upload (2026-08-28)

Recorded because the diagnosis is reusable. `POST /pro/v1/packages/{id}/upload`
with a real signed installer answered **403 with a CloudFront HTML page** in
~30 ms. Root cause, confirmed by the API team: the IP had been added to a WAF
blocklist under **XSS attack detection**, and "including plist/XML content within
request body can trigger the detection".

How it was localised, in order, because the first two hypotheses were wrong:
not size (10 MiB of filler passed); not the SDK's request shape (replaying the
exact bytes through curl succeeded whenever the payload was benign); not the
protocol version (blocked on both); **it was the file's own bytes** — truncating
the installer put the boundary between 512 B and 2 KiB, exactly the span of the
xar zlib-compressed table of contents whose uncompressed form is XML carrying an
RSA `<signature>`. The decisive control was the *retired* gateway: byte-identical
content, same credential, same invocation, `apigw.jamf.com` reached Jamf and
`api.jamfcloud.com` blocked.

**Two failure modes were in play at once and are indistinguishable from the
response**: a payload rule blocks one request, and enough of them blocklist the
*IP*, with the same status, HTML and `x-amz-cf-id`. ~150 probe requests during
the investigation triggered the second, so **the investigation caused a second,
broader outage**. When re-probing an edge block: keep volume low, always
interleave a benign control in the same invocation, stop as soon as the answer is
in.

Verified fixed across widening scope — a real 9.8 MiB signed `.pkg` (OK in 3.4 s),
both branding uploads, Classic plain-XML writes, Classic XML carrying an embedded
mobileconfig, and all eight Classic profile-payload roundtrips (quote, ampersand,
line-break and reserved-character matrices). That last row mattered most: Classic
is XML end-to-end across 617 operations, so a live rule would have taken out most
of the SDK's write surface. **No SDK change was needed and none should be added** —
do not reshape a multipart body or escape plist content to placate a WAF.

---

### JCDS direct S3 upload: initiate, put, refresh (2026-10-27)

`POST /pro/v1/jcds/files` issues temporary AWS credentials and the upload goes to
S3 directly, instead of through `UploadPackageV1`. The whole route is deprecated
upstream (2025-08-28) and was still served. Probed on two environments, each with
a bogus path in the same namespace as the control (`403 BAD_PERMISSIONS`) and a
`GET /pro/v1/packages` control (`200`): one with a Jamf Cloud (JCDS) distribution
point in the US, one with an Amazon S3 distribution point in the EU. Fixtures are
placeholders.

- **Initiate is `201`** with `accessKeyID`, `secretAccessKey`, `sessionToken`,
  `region`, `bucketName`, `path` and `uuid`. The path is always `tmp/{uuid}/`,
  trailing slash included. The object key is
  `path + fileName`. `expiration` is Unix seconds, **3600 s after the call**. The
  bucket is regional, whatever the distribution point is set to.
- **Renew takes no parameters and answers `200` with empty location fields.**
  `region`, `bucketName` and `path` are `""` and `uuid` is the zero UUID; only the
  key, secret, token and `expiration` are usable, and the access key is different
  from the initiate's. A renew made with no initiate on the client answers the
  same shape. **Renewed credentials write to the initiate's path**:
  initiate, renew, then a put with the renewed credentials succeeded and the file
  registered.
- **The credentials can put and run a multipart upload under the issued path, and
  cannot read.** `HeadObject` is `403`. An upload cannot be verified from the
  client's side; the package record is the check. The bucket removes objects under
  `tmp/` daily (`rule-id="Remove temp files from S3 daily"` on the PutObject
  response).
- **The file reaches the inventory only after a refresh**, and registration lag
  grows with size: 1 MiB listed within 3 s of the first refresh; 2 GiB, uploaded
  in 3m15s with `aws s3 cp`, was absent from `GET /jcds/files` at four refreshes
  in the first minute or two after the last byte and present at the next look,
  about two minutes after it landed. The exact lag was not measured. A poll has
  to wait minutes for a large file.
- **The first refresh after a large upload is synchronous, and races the edge's
  30 s timeout.** It holds the request open while Jamf Pro processes the file.
  Four 1 GiB uploads through `jcdsupload` on an EU JCDS environment, each
  followed at once by `POST /jcds/refresh-inventory?file-name=…`:
  two answered `204` (one after 30.04 s), two answered a CloudFront
  `504 Gateway Timeout` (one after 30.21 s). **The 504 is not a failed refresh**:
  the file was listed at full size afterwards, and in the timed run the next
  refresh answered in 228 ms and the record was `READY` at once. Whether a 1 GiB
  refresh 504s is a coin toss. **At 8 GiB it is certain**: uploaded in 12m52s
  (the same ~11 MiB/s as 1 GiB, 1024 parts of 8 MiB), then six refreshes in a
  row each held for 30 s and answered `504` — a refresh sent while processing is
  under way waits on it too, not only the first — and the seventh answered `204`
  after 14 s, at 3m15s, with the record `READY` at 8589934592 bytes. Processing
  runs at roughly 24 s per GiB, which fits the 2 GiB observation above. The
  transport does not retry it — a POST is never retried on a 5xx — so a caller's
  poll treats a refresh 504 as "keep polling". A `DELETE /jcds/files/{name}`
  sent while that refresh is still running answered `400` with empty `errors`,
  and succeeded once it had finished.
- **Order does not matter on a JCDS environment.** Upload, refresh, create the
  package record, refresh converged to `cloudTransferStatus: READY` with `size`,
  `md5` (the S3 ETag, for a single-part object), `sha256` and a `SHA3_512`
  `hashValue`. Creating the record first and uploading after converged the same
  way, so the Jamf Pro UI's order is a convention rather than a requirement.
  `POST /packages` itself needs `suppressRegistration`, `suppressUpdates`,
  `suppressFromDock` and `suppressEula`, each answered `400 INVALID_FIELD` when
  absent.
- **On an Amazon S3 distribution point the upload and the inventory entry work
  and the package record never links to the file.** `GET /jcds/files` lists it
  (`region: eu-west-2`), and the record stayed `cloudTransferStatus: ""` with no
  hashes or size through refreshes every 15 s for a minute (and 5 s after the
  record was created on an earlier run). Longer waits were not tried.
  `requirePackageStore` already skips such tenants.
- **`GET /jcds/files/{name}` answers `200 {uri}`**, a CloudFront URL.

The SDK implements the S3 leg as `jcdsupload`
([STYLE.md](STYLE.md#jcdsupload-the-s3-upload-route)). Acceptance:
`TestAcceptance_Pro_JCDS_UploadSinglePart` and `TestAcceptance_Pro_JCDS_UploadMultipart`.

## PATCH content types (2026-10-04)

**Every PATCH content type the specs declare is the one the server enforces,
which is why the transport no longer has a default for a PATCH body.** The
transport used to send `application/merge-patch+json` for a PATCH with no type
named, and every generic PATCH to the Platform device endpoints failed. All 28
generated PATCH operations were sent `{}`, against a bogus identifier where the
path takes one, under both types. The four `securitycloud` and the
`aigovernance` operations were probed the same day from a second environment
that has a Security Cloud tenant and the AI Governance capability, and
`UpdateDistributorConfiguration` with an organization credential, each beside a
`200` read control and a `text/plain` request as a third type:

| server behaviour | operations | agrees with the spec |
|---|---|---|
| merge-patch only — JSON is `415` | `UpdateBlueprint`, `UpdateDigicertTrustLifecycleManagerV1`, `UpdateVolumePurchasingLocationV1`, `UpdatePatchSoftwareTitleConfigurationV3`, `UpdateAdcsSettingsV1`, `UpdateZtnaAppV1`, `UpdateZtnaGatewayV1`, `UpdateZtnaGroupedGatewayV1`, `UpdateDnsZoneV1` | all nine |
| JSON only — merge-patch is `415` | `UpdateVenafiV1` | yes |
| JSON only — merge-patch is `400 BAD_REQUEST` "malformed or the content type is not supported" | `UpdateDevice`, `UpdateDeviceGroup`, `UpdateDeviceGroupMembers` | all three |
| both reach the service | the other ten `pro` operations; `aigovernance` `UpdatePolicy` (both reach body validation, `400 VALIDATION_FAILED`); `account` `UpdateDistributorConfiguration` (both reach the upstream call and get its `400 UPSTREAM_ERROR`). For the last two `text/plain` is `415`, so the type is checked | no conflict |

The Platform device rows are the ones a reported consumer hit — `400` for every
body, `204` for the same body as JSON (traceId
`3402e53b10de8a3658771b26596bfab7`), and the SDK's typed methods were never
affected because they pass the spec's type. Defaulting to JSON instead would
break the nine merge-only rows the same way, so a PATCH body without a type is
refused before anything is sent. Every generated method names its type; only a
caller of the generic transport sees the refusal.

---

## Pagination

`ListAllPages` computes each page's offset by multiplying the *requested* page
size, so if the true cap is lower than requested, page N+1 skips the untransferred
tail of page N **with no error at any layer**. That is why the default is scoped
as narrowly as the evidence.

- **Every `pro`-package, `totalCount`-style list operation clamps `page-size` at
  exactly 2000, silently, with zero exceptions found.** Verified by seeding real
  data past 2000 rows and comparing a `page-size=5000` request's returned count
  against the seeded total, across **33 operations** of wildly different resource
  shapes: `ListGroupsV1`/`V2`, `ListAccountsV1`, `ListEnrollmentAccessGroupsV3`,
  and 29 History operations. No skip or overlap at any 2000/2001 boundary. Hence
  `defaultMaxPageSize` bakes 2000 in for the whole pro+totalCount combination
  (110 of 112 pro list operations).
  - Re-confirmed 2026-08-31 on `/inventory-preload/history` (both the `/v1/` and
    unversioned forms) against a tenant holding 2052 rows: `page-size=5000`
    returned exactly 2000, and pages 0 and 1 at `page-size=2000` had **zero
    overlap and a union of exactly 2052**. `TestAcceptance_Pro_InventoryPreload_HistoryUnversioned`
    keeps a duplicate check on the walk while the tenant stays over 2000 rows.
  - **The page-size parameter name is not uniform.** Unversioned
    `GET /inventory-preload` reads `pagesize` and ignores `page-size`; every other
    pro list reads `page-size`. Configured via `pageSizeParam`, and load-bearing:
    a list whose page size is silently dropped returns the server's own default
    while `ListAllPages` multiplies offsets by 2000.
- **Deliberately excluded:** `ListUsersV1` (`hasNext`) and `ListSiteObjectsV1`
  (`rawArray`) were not in the verified sample and fail differently under a wrong
  cap — `hasNext` can skip a chunk between pages, `sizeCheck` can stop early and
  truncate the whole remainder. Both stay at 100.
- **`devices/v1` hard-rejects rather than clamping**: `page-size>1000` returns a
  structured 400 (`"Page size must not exceed 1000"`), so `ListDevices`,
  `ListDeviceApplications` and `ListDevicesForUser` set `maxPageSize: 1000`
  explicitly. Same SDK, same generator, genuinely different backend — which is
  exactly why the pro default is not extended to other packages.
- **No other package's cap has been probed.** Classic, DeviceGroups, Blueprints,
  DDMReport and ComplianceBenchmarks stay at 100.

**Security Cloud: only two of four `totalCount` ops actually paginate.**

| op | honours `page`/`page-size`? | wire cap |
|---|---|---|
| `ListZtnaAppsV1` | yes | **1000** (undocumented; `page-size=99999` → 400) |
| `ListUemConnectorSyncRunsV1` | yes | **100** (spec-documented, wire-confirmed) |
| `ListZtnaGatewaysV1` | **no** — params ignored entirely | n/a |
| `ListUemConnectorsV1` | **no** | n/a |

The last two declared a `{totalCount, results}` envelope but always return the
complete list in one shot (`page=99&page-size=1` still returns everything). With
`pagination: totalCount` configured, `hasNext = (page+1)*pageSize < totalCount`
would have looped and **concatenated the same full list repeatedly** on any tenant
with more than 100 — a duplication bug, the mirror image of the truncation risk.
Fixed by dropping the `pagination` key from both.

**AI Governance:** `page`/`page-size` honoured on `/policies` and
`/policies/{id}/versions` (max 500, enforced with a 400); **`GET /v1/tools`
ignores them** and returns the whole catalogue.

**Genuinely untestable, not merely unverified** — listed so nobody re-litigates
the same wall: `compliance-benchmarks/*` (backend 500s tenant-wide),
`blueprint-components` and `enrollment/languages` (fixed catalogs of a few dozen
rows), `pki/adcs-settings/{id}/history` (create needs real X.509 material),
`patch-software-title-configurations/{id}/history` (needs a `softwareTitleId`
from Jamf's external catalog), `cloud-idp/{id}/history` (**no create endpoint
exists at all**), `mdm/commands` (needs a device with a live push channel).

---

## Required query parameters (2026-09-01)

The generator emitted every query param behind a zero-value guard, spec-required
ones included, so a caller passing the zero value sent a request with the
parameter missing. Twelve call sites across five packages were affected; the
emission rule and the one carve-out are in
[STYLE.md](STYLE.md#query-parameter-emission-a-required-param-carries-no-guard).
Probed on the EU gateway, tenant-scoped for Security Cloud and
environment-scoped for the rest, each with a 200 control in the same
invocation. **Absent and empty are different requests on every endpoint here,
and the empty one is the better error in every case but one.**

| endpoint | param omitted | param sent empty | valid value |
|---|---|---|---|
| `GET /securitycloud/v1/activation-profiles` | `400 BAD_REQUEST` "Required parameter 'origin' is not present." — the service's own envelope, no `errors[]` | `400 INVALID_FIELD` "Unknown origin value." — the declared `ApiError` shape | `origin=PUBLIC_API` → 200 |
| `GET /ddm/report/v1/devices/{id}/declarations` | `400`, `field: "filter"`, "Required request parameter 'filter' for method parameter type String is not present", `code: null` | `400`, `field: null`, "Unable to parse RSQL filter" | `filter=active==true` → 200, 28 rows |
| `GET /pro/v1/jamf-package` | `400` with an **empty** `errors` array — nothing at all to act on | `400 INVALID_FORMAT` "Please ensure your application name is alphanumeric" | `application=protect` → 200 |
| `GET /pro/v1/managed-software-updates/plans/group/{id}` | **200** | **200** | `group-type=COMPUTER_GROUP` → 200 |
| `GET /pro/v3/patch-software-title-configurations/{id}/export-report` | `400` (report has 0 rows) | **500** | two-column list → `400`, same as omitted, for the 0-row report |

Three findings in that table.

**`group-type` is `required: true` and the server does not enforce it.** All four
of `COMPUTER_GROUP`, `MOBILE_DEVICE_GROUP`, empty, and omitted answer 200 with
the same body on group id 1 (Jamf Pro 11.31.1); only `group-type=BOGUS` is
refused, `400 INVALID_REQUEST_PARAMETER_TYPE` quoting the Java enum
`com.jamfsoftware.managedsoftwareupdates.web.dto…`. So required-ness there is
documentation, not validation. `TestAcceptance_Pro_MdmUpdates_GetGroupPlansV1`
pins all three behaviours and fails if the server starts enforcing it — that
method had no acceptance test at all before this change.

**`columns-to-export` is the one case where sending the parameter is worse than
omitting it, and it is the reason for the carve-out.** It is `required: true`
*with* a nine-column default, which OpenAPI forbids. Against a config whose
patch report has zero rows, omitting it and passing a valid two-column list both
answer `400` with an empty `errors` array — the "empty report is a 400 here"
behaviour `assertPatchExportReport` already documents — while
`columns-to-export=` answers **500**. Substantive default ⇒ absence is defined
⇒ keep the guard.

**`GET /pro/v1/jamf-package` rejects an underscore.** `application=JAMF_PROTECT`
is `400 INVALID_FORMAT` on the same "must be alphanumeric" rule as the empty
value; `protect` and `PROTECT` both answer 200. The spec constrains the param to
no enum, so the vocabulary is wire-only.

---

## Blueprints (`blueprints`) — environment scope

### A component configuration is stored as its writer sent it, and the UI writes numbers as strings (2026-09-15)

Probed under environment scope on `eu`, with `GET /blueprints/v1/blueprints/{id}`
at 200 and a bogus path in the same namespace returning `403 BAD_PERMISSIONS` as
the control in the same invocation.

**A blueprint component `configuration` is validated on write and then served
back verbatim.** The service deserialises the document into its own typed
models — so Jackson's string-to-number coercion applies, and the declared
bounds are still enforced — but it does not re-serialise from those models on
read. Whatever JSON scalar encoding the writer used is what every later read
returns.

**The Jamf Pro web UI writes these scalars as JSON strings.** `<blueprint-ui-swu>`
was built in the UI and `GET` returns:

```json
{"identifier":"com.jamf.ddm.software-update-settings","configuration":{
  "Beta":null,
  "Deferrals":{
    "MajorPeriodInDays":{"Value":"5","Included":true},
    "MinorPeriodInDays":{"Value":"2","Included":true},
    "SystemPeriodInDays":{"Value":"6","Included":true},
    "CombinedPeriodInDays":{"Value":"1","Included":true}},
  "Notifications":{"Enabled":false,"Included":false},
  …}}
```

`OptionalPeriodInDays.Value` is `type: integer, format: int32, minimum: 1,
maximum: 90`. The same tenant, same environment, written through the SDK's own
generated types (`<blueprint-sdk-swu>`), reads back `{"Value":5,"Included":true}`
— so this is the writer's encoding surviving, not a property of the field.

**That is what broke the Terraform provider.** `Component.Configuration` is
`json.RawMessage`, so the transport never decodes a configuration and the
consumer does: `FromRawConfiguration` unmarshals the raw bytes into
`blueprints.SoftwareUpdateSettingsConfiguration`, and a strict decode fails
with `json: cannot unmarshal string into Go struct field
SoftwareUpdateSettingsConfiguration.Deferrals.MajorPeriodInDays.Value of type
int`. Go's decoder stops at the first fault, so the whole component was dropped
from state and `terraform plan -generate-config-out` emitted a resource missing
a component the blueprint has — `terraform-provider-jamfplatform#431`. The
software-update *enforcement* component in the same blueprint decoded fine
because its scalars happened to be written bare.

**Four probes establish the shape of it**, each a create-then-read on this
environment:

| written | read back | note |
|---|---|---|
| `"Value": 5` (integer) | `5` | the SDK's own encoding round-trips |
| `"Value": "5"` | `"5"` | echoed verbatim |
| `"Enabled": "true"`, `"Included": "true"` | `"true"`, `"true"` | quoted booleans are accepted and echoed too |
| `"version": "2"` | `"2"` | a declared-required integer is no different |

So it is not confined to `Value`, to one component, or to integers. The
`passcode-settings` component behaves identically — `MinimumLength`,
`MaximumFailedAttempts` and `MaximumInactivityInMinutes` all echo the quoted
form — which matters because the same 8 integer `Value` properties live under
Apple's PascalCase DDM payload keys there.

**The store does validate, and that is what lets the SDK's tolerance be
narrow.** A string that is not a number never reaches a read:

```
POST …/blueprints  {"Deferrals":{"MajorPeriodInDays":{"Value":"abc","Included":true}}}
→ 400 INPUT_MISMATCH  steps[0].components[0].configuration.Deferrals.MajorPeriodInDays.Value
  "Cannot deserialize value of type `java.lang.Integer` from String \"abc\": not a valid `java.lang.Integer` value"
```

and the bounds are enforced against the coerced value, in both encodings:

```
"Value": 500   → 400 MAX  steps[0].components[0].configuration.deferrals.majorPeriodInDays.value  "must be less than or equal to 90"
"Value": "500" → 400 MAX  (identical body)
```

Note the field path in the `MAX` errors is lowerCamelCase while the
`INPUT_MISMATCH` one is the wire spelling: deserialisation reports the JSON
path and bean validation reports the Java property path. Neither is a rename.

**The SDK's fix is a read-side coercion emitted per type**, driven by
`config.lenientScalarRoots` naming the `Component` union — 67 generated
`UnmarshalJSON` methods across the subtree, no change to any field type,
signature or marshalled body. A failure names the field it came from —
`Deferrals.SystemPeriodInDays: OptionalPeriodInDays.Value: json: cannot
unmarshal string into Go value of type int` — which is the shape the original
diagnosis rested on. Mechanism:
[STYLE.md](STYLE.md#lenient-scalar-decoding). The generated decoders coerce a
JSON string only when the text is a valid JSON scalar of the declared kind, so
`"abc"` still fails — which costs nothing, the server having refused it on the
way in.

**Report upstream: a read should serialise from the service's own model.** The
validated value is already in hand at write time; echoing the request document
instead makes every consumer's decoder tolerate its own UI's encoding. It is
also unbounded — any writer's encoding becomes a permanent property of that
blueprint — and a consumer cannot tell a UI-built blueprint from an API-built
one without inspecting raw JSON.

`TestAcceptance_Blueprint_UIWrittenScalarsDecode` asserts both halves: that the
quoted form still arrives (failing the day the service starts normalising,
which is when the tolerance can be deleted), and that it decodes.

### Blueprints do not support sites; sites reach the platform as *divisions* (2026-09-11)

Probed under environment scope on `eu`, on a tenant that has one Jamf Pro site
(`{"id":"1","divisionId":"<division-uuid>","name":"<division-1>"}`
from `GET /pro/v1/sites`), so divisions exist there.

**No site or division field exists on the blueprints API, in either direction.**
`CreateScope` and `BlueprintScope` carry `deviceGroups` and nothing else, and
all 23 blueprints on the tenant returned exactly the declared key set — list,
detail, `report` and both `blueprint-components` reads included, with no
undeclared key anywhere.

**A 201 proves nothing here, because the create ignores unknown fields.**
`POST /blueprints/v1/blueprints` with `{"totallyBogusField":"x"}` answers 400
naming only the three missing required fields, so Jackson is lenient and every
guessed spelling is silently dropped. One create carrying `siteId`, `sites`,
`site{id,name}` at the top level *and* inside `scope`, plus a second round of
`siteIds`, `siteIdentifier`, `siteName`, `jamfProSiteId`, `siteScope`, all
read back absent. **The read-back is the only oracle** — do not read an
accepted body as support for a field.

The spec agrees and is not merely lagging: `external/blueprints` is
**byte-identical from v2082 through v2176**, and no Platform spec in
`external/`, `internal/stage` or `internal/dev` contains the string `site`.

**Divisions are the real mechanism, and the API refuses to touch them.** The
blueprints spec documents them in prose only — no schema property, so the
SDK cannot even express one:

```
PATCH {"divisionId":"<division-uuid>"}   -> 400 [DIVISION_ASSIGNMENT_NOT_ALLOWED] divisionId:
                                            "Field 'divisionId' cannot be set through the public API for blueprint '…'."
PATCH {"divisionId":null}                -> 400 identical — matches the spec's "whether it carries a value or `null`"
PATCH {"description":"…"}                -> 400 Size steps (the ordinary body validation), so the division check runs FIRST
POST  {…,"divisionId":"<division-uuid>"} -> 201, silently ignored
```

The POST asymmetry is worth reporting: PATCH refuses loudly, POST swallows it,
and the POST description says nothing about divisions. That the create really
did *not* assign is established by oracle rather than by reading: a follow-up
patch to that blueprint answers the ordinary `400 Size steps`, not the
`409 DIVISION_PATCH_NOT_ALLOWED` the spec declares for an assigned blueprint.
That 409 remains untested — the tenant has no division-assigned blueprint, and
one cannot be created through this API.

### A blueprint created with no steps can never be patched (2026-09-11)

`CreateBlueprintRequest.steps` declares `minItems: 0` and the create accepts
`[]`. `PATCH` is `application/merge-patch+json`, the server validates the
**merged** entity, and it enforces `steps` size 1..100 on the result — so a
blueprint stored with no steps rejects every patch, including one that never
mentions steps:

```
POST   {…,"steps":[]}                                   -> 201
PATCH  {"description":"merge-patch works"}              -> 400 Size steps: "size must be between 1 and 100"
```

Established by contrast, not by reading the message: the identical
description-only patch against a blueprint created with one
`com.jamf.ddm.math-settings` step answers **204** and its step survives. So the
rejection is the stored state. `UpdateBlueprintRequest.steps` declares no
bounds at all, so the constraint is undeclared on the operation that applies it,
and `CreateBlueprint` + `UpdateBlueprint` is an unreachable SDK sequence.
Pinned by `TestAcceptance_Blueprint_EmptyStepsCannotBePatched`. Report upstream.

### The create's `href` names an internal host (2026-09-11)

`POST /blueprints/v1/blueprints` answers `{id, href}` with both `href` and the
`Location` header pointing at an internal gateway service hostname, on the path
`/api/blueprints/v1/blueprints/{id}` — so it carries both a host a consumer
cannot reach and the `/api` prefix the GA gateway does not serve. It is not callable by this SDK or by a consumer. Same defect class as
App Installers' create href; `CreateResponse.ID` is the usable identifier.

### PATCH requires `application/merge-patch+json`

The spec declares that as the only request content type and the server enforces
it: `Content-Type: application/json` answers
`415 UNSUPPORTED_MEDIA_TYPE — "Supported types: [application/merge-patch+json]"`.
`UpdateBlueprint` already routes through `DoWithContentType` with that value, so
this is pinned by construction rather than by a test.

### `com.jamf.ddm-strict` is live, and accepts declaration types its spec does not list (2026-09-30)

v2362 published the first schema for the "All Declarations" component. EU
environment credential, `GET /devices/v1/devices?page-size=1` at 200 as the
control in the same invocation:

- `GET /blueprints/v1/blueprint-components/com.jamf.ddm-strict` → **200**
  `{"identifier":"com.jamf.ddm-strict","name":"All Declarations","description":"All Declarations","meta":{"supportedOs":{}}}`,
  twice; `com.jamf.ddm-bogus` → `404 NOT_FOUND` as the control. The component
  list carries 17 identifiers including it.
- A create carrying a `com.apple.configuration.package` and a
  `com.apple.configuration.screensharing.host.settings` declaration answered
  **201**, and the read-back returned both verbatim (key order aside).
- **A create carrying `"type": "com.apple.configuration.bogus"` also answered
  201** and read back unchanged. The spec's `declarations` items are a closed
  `oneOf` over eleven types with a full discriminator mapping; the service does
  not enforce it. So a declaration the SDK has no variant for can arrive on a
  read, and the generated union decodes it with `Type` set and every variant
  pointer nil — which also means re-marshalling that item through the union
  emits only `{"type": …}`. SDK methods never re-marshal a configuration
  (it is `json.RawMessage` on `Component`), so the loss is a consumer's only
  if they round-trip through the typed union.
- Scope needs a real group: `scope.deviceGroups: []` is
  `400 NotEmpty` on `scope.deviceGroups`, checked before the component body.

Both probe blueprints were deleted (204, re-read 404), and no `sdk-` blueprint
or group remained after the acceptance lane.
`TestAcceptance_Blueprint_DeclarationsComponentRoundTrip` pins the round trip
and the unlisted-type acceptance.

### Configuration-profile payloads: named keys beside a wildcard are type-checked, and `extensiblesso` is disabled (2026-10-14)

Probed for `appleschemas/profiles`, whose validator used to skip a dictionary
that accepts arbitrary key names entirely. EU environment credential;
`ListBlueprints` at 200 as the control, and one create per case on a
`com.jamf.ddm-configuration-profile` component, so each status is that
payload's alone:

```
applicationaccess  safariAllowJavaScript:false                     -> 201
applicationaccess  safariAllowJavaScript:"notabool"                -> 400 VALIDATION_FAILURE
firstethernet.managed  AutoJoin:true                               -> 201
firstethernet.managed  AutoJoin:true, PayloadVersion:1             -> 201
firstethernet.managed  AutoJoin:true, PayloadVersion:"x"           -> 400 VALIDATION_FAILURE
applicationaccess  safariAllowJavaScript:false, PayloadVersion:"x" -> 400 VALIDATION_FAILURE
firstethernet.managed  AutoJoin:"notabool", VendorThing:{a:[1,"b"]} -> 201, both read back verbatim
```

`com.apple.firstethernet.managed`'s root accepts arbitrary key names and also
declares the common `Payload*` keys. Everything beneath the wildcard is stored
untouched whatever its value, but a declared key beside it is still
type-checked. The validator now follows package `declarations`: the wildcard
suppresses only the unknown-key finding
(`TestValidate_NamedKeysBesideAWildcardAreChecked`). The evidence is a common
metadata key, and the K row shows that check fires on a plain payload too. The
one payload whose wildcard sits beside Apple-documented keys,
`com.apple.extensiblesso.ExtensionData` (38 of them), could not be probed:

```
com.apple.extensiblesso (any body, valid or not) -> 400 INVALID_INPUT
  steps[0].components[0].configuration.payloadContent[0].payloadType: Payload disabled: com.apple.extensiblesso
```

every time, ahead of body validation. So the service refuses a payload type the
table carries and `profiles.Validate` passes. Whether `disabled` is per
environment or global is not established from one environment. Every probe
blueprint that was created was deleted, and a re-list of the probe prefix
came back empty. Report upstream.

### `com.jamf.alme` (Jamf App Catalog) is live ahead of the bundle (2026-12-09)

Probed under environment scope on `eu`, a static device group with no members as
the scope so nothing deploys, and `ListBlueprintComponents` at 200 as the control in
the same invocation. The component is carried by the `jamf-app-catalog` spec
overlay (see [STYLE.md](STYLE.md#spec-overlays)); the bundle does not declare it
yet.

**Round-trip.** Create and read agree on every schedule form: `daily`; `weekly`
with `repeatFrequency`, `weekDays` and `endDate`; `monthly` with `monthDays`;
several windows on one app; `timeZone`.

**Server validation** (field checks run before business rules; `scope` must be
present and `scope.deviceGroups` non-empty, else `400 NotNull` / `NotEmpty`
before any component is looked at, but a device group's *existence* is not
checked at create):

| input | answer |
|---|---|
| `weekly` without `weekDays` or `repeatFrequency` | `400 FIELD_IS_REQUIRED` |
| `monthly` without `monthDays` | `400` |
| the same `appId` twice in one component | `400 ITEM_ALREADY_EXISTS` |
| an `appId` the catalogue does not hold | `400 NOT_FOUND` |

**Where the wire disagrees with the overlay's schema** (the overlay follows the
source; the cost is recorded here):

- `apps: []` is accepted (`201`) against `minItems: 1`.
- The schema's example `appId` `"0F3"` does not exist (`NOT_FOUND`).
- `schedule: null` reads back as `{}` through the SDK.

**The App Catalog is a subset of the App Installers titles**
(`GET /pro/v1/app-installers/titles`): 189 of the 377 titles on `eu` are catalogue
apps, 188 answer `NOT_FOUND` (swept 2026-12-09). Not every installer title is a
catalogue app: `027` and `029` are absent, while `0BC` (Chrome), `0C9` (Slack),
`0F9` (Zoom), `0B3` (Firefox) and `5E3` (Teams) are valid.

**Nothing on a title says which.** The list row (`id`, `bundleId`, `titleName`,
`publisher`, `iconUrl`, `version`, `installationPathShared`) and the detail read
(`sizeInBytes`, `minimumOsVersion`, `architecture`, `mediaSourceType`,
`originalMediaSources`, `packageSigningIdentity`, `launchDaemonIncluded`,
`notificationAvailable`, `suppressAutoUpdate`, `availabilityDate`, …) carry the
same keys for a member and a non-member, and a 60-title stratified sample (30 each)
found no field that separates them: `mediaSourceType`, `architecture`, `language`
and the notification and daemon flags are evenly split or constant. Only two
weak tendencies appeared, neither usable as a test: every sampled member has
`availabilityDate` from 2026-09 onward (so an older date reads as absent, but half
of the newer ones are absent too), and all eight `installationPathShared: true`
titles are absent. Membership is per publisher too, not per vendor — 23 of 218
publishers are mixed (Adobe: 4 present, 54 absent; Microsoft: 16 and 3). The
component's own record (`GET /blueprint-components/com.jamf.alme`) carries only
`meta.supportedOs: {}`, and there is no catalogue list endpoint.

**A membership check that stores nothing exists: one create that cannot succeed.**
`POST /blueprints/v1/blueprints` validates every `apps[n].appId` and answers one
`400` listing a `NOT_FOUND` per unknown index
(`steps[0].components[0].configuration.apps[n].appId`), not just the first. A
request that also carries an id no catalogue holds therefore can never be created,
yet still reports on every other id, up to the component's 40-app limit. The sweep
above was ten such requests (one sentinel plus 39 titles each), all `400`, nothing
stored, the blueprint list unchanged. The acceptance test uses the same form. The
request still needs a non-empty `scope.deviceGroups` and a non-blank `name`
(each refused first, `400` `NotEmpty` / `NotBlank`), but the group need not
exist: a zero-UUID group with a valid app answers `201` (probed 2026-12-09, deleted).
So the sentinel, not the group, is what guarantees nothing is stored.

**For a consumer (the Terraform provider), from the above.**

- **Where `appId` comes from.** Users will take it from the App Installers titles
  data source, or the provider will resolve a title *name* to an id. Either way the
  id is an App Installers id, which is a superset of the catalogue: about half of
  the titles on `eu` are refused. A resolver cannot make a title valid; it can only
  find the id.
- **Name resolution is safe enough, bundle id is not.** In the 377 titles on `eu`,
  `titleName` is unique except for one pair (`ExpressVPN`, two ids, both absent from
  the catalogue); `bundleId` repeats across 19 groups of titles. Resolve on
  `titleName` (case-insensitive) and fail on an ambiguous match, as the SDK's
  `Resolve…ByName` methods do; never on `bundleId`.
- **Validate at plan time, by default, only when the plan will write.** Decided
  2026-12-09. Run the probe below from the resource's plan modification when the
  planned action is a **create or an update**, and **never** for a no-change plan, a
  destroy, a refresh, a read or an import: those do not send the alme config, so a
  probe there is a request for nothing and a title that has since left the
  catalogue must not fail a plan that changes nothing. In framework terms: skip when
  the plan is null (destroy) or equal to the state (no change); on update skip when
  no alme component differs. Skip too when any `appId` is still unknown at plan time
  (a name resolved from a data source that has not been read yet), and leave that
  to the create. Offer a provider-level switch to turn it off, since it costs one
  extra `POST` per planned resource.
- **Confirmed absence is an error; an unusable probe is not.** The server's
  `NOT_FOUND` for an `appId` is what the create would answer, so report it as an
  error on that app's attribute — not stale in any way that matters, since a title
  that leaves the catalogue before apply fails there instead. Say it is not in the
  Jamf App Catalog even though App Installers lists it. A probe that cannot be read
  (sentinel missing from the errors, a non-400, a transport error) is a warning at
  most: fall through to the create, which stays the authority and reports the same
  per-index errors. Resolve names before the probe so indexes map back to
  attributes.
- **Probe with a sentinel.** Send a create that cannot succeed: a non-blank `name`,
  any non-empty `scope.deviceGroups` (the group need not exist), and the apps to
  check followed by an id no catalogue holds, e.g. `ZZZ-NOT-A-TITLE`, **last**.
  Require the sentinel in the error list; if it is missing the server stopped at
  the first error and every id after it is unchecked, so treat the probe as
  unusable rather than as "all available". At most 40 apps per request, the
  component's own limit. Never drop the sentinel: a valid list with a fake group is
  created.

## Jamf Security Cloud (`securitycloud`)

### URL shape

The gateway is a catch-all proxy; the path globs in the api-product definition
are **audit** rules covering mutating methods only, and must not be read as a
routing allowlist.

| form | result |
|---|---|
| `/api/securitycloud/tenant/{t}/v1/dns/zones` | 200 — what the SDK builds, and the only form the audit globs match |
| `/api/securitycloud/v1/tenant/{t}/dns/zones` | 200 — also routed; what the SDK sent before 2026-08-21 |
| `/api/securitycloud/tenant/{t}/dns/zones` | **403** — the versionless form the published spec declares |
| `/api/securitycloud/tenant/{t}/uem-connect/v1/connectors` | 200 — UEM Connect carries its own in-path version |

**Routing is indifferent to the order; auditing is not.** The matcher is
`audit-plugin`: `CompileGlob` renders `**` as `.+` (one-or-more, never matching
empty) and matching happens on the raw inbound path with `/api/securitycloud`
removed, before rewriting. Every glob is `/vN/<svc>/…` or `/**/vN/<svc>/…` —
version *after* the wildcard — so a stripped path only matches when the tenant
segment precedes the version. Sending version-first meant **19 of 27 mutating
Security Cloud operations executed but were never audited**. Fixed in the SDK via
`tenantFirstNamespaces`, not upstream: one allowlist entry beats five region
files of new globs. Recompute coverage after any change to either side — the
answer is not guessable.

The tenant segment must be the tenant **UUID**: a tenant name returns
`400 REQUEST_CONTEXT_NOT_PROVIDED` and another organisation's tenant ID returns
`403 OWNERSHIP_FORBIDDEN`, so a failing tenant segment is distinguishable from
both an unrouted path and a privilege failure.

**Not routed** (403 with credentials that reach every other Security Cloud path):
the `jsc-api-gateway` ping, `securitycloud-devices`' `GET /v1/…/devices`, and
**every `/v2/groups/{id}` method** — see below.

### Device groups `PUT /v2/groups/{id}` is FIXED, and the hold is lifted (2026-09-04)

**The handler defect recorded in the section below was fixed the next day, and
the fix window is narrow enough to state exactly: between 12:51 and 13:33 BST on
2026-09-04.** A run of `TestAcceptance_SecurityCloudUpdateDeviceGroupV2` at
12:51 still got the `404`; a run at 13:33 succeeded. Nothing in the SDK changed
between them.

**It is a real fix, not a status change.** The failure mode a status check
cannot see is a handler that accepts a write and discards it, so the rename was
**read back**. Three cycles, raw curl so the payloads are not mediated by the
SDK, with an environment credential on `eu`:

```
control  bogus path                    -> HTTP 403        (unrouted tell, this namespace)
POST /securitycloud/v1/groups          -> {"id":"b0693661-…","name":"sdk-v2put-verify-1-31843"}
PUT  /securitycloud/v1/groups/{id}     -> HTTP 200        {"id":"b0693661-…","name":"…-v1ok"}
PUT  /securitycloud/v2/groups/{id}     -> HTTP 204        (empty body, as declared)
GET  /securitycloud/v2/groups          -> name is "sdk-v2put-verify-1-31843-v2applied"   ← PERSISTED
DELETE /securitycloud/v1/groups/{id}   -> HTTP 204
```

3/3 identical. The `403` control in the same invocation is what rules out the
`204` being a router artefact, and the read-back through `GET /v2/groups` — a
different operation from the one written — is what rules out a write the handler
accepted and dropped.

**Two layers were broken here, and fixing the first made the second visible.**
The 403 → 404 transition on 2026-09-03 was the v2 `PUT` policy change
deploying, and the diagnosis at the time — recorded below — concluded "the
remaining gap is the rollout". The rollout did land. It then exposed an
independent defect in the v2 handler behind it, which is why the hold outlived
the authorization fix by a day. **A 403 clearing is not the same event as the
capability arriving**; that is the part worth carrying forward.

**What it cost to lift the hold.** `securitycloud-device-groups-api.yaml` is
ingested at v2082, taking v1942's two withdrawals with it: `GET /v1/groups` and
`PUT /v1/groups/{groupId}`. Removed from Go — all breaking:
`ListDeviceGroupsV1`, `UpdateDeviceGroupV1`, `ResolveDeviceGroupV1IDByName`,
`ResolveDeviceGroupV1ByName`, `ApplyDeviceGroupV1`, and the
`GroupListResponse = []GroupListItem` alias the withdrawn list was the only user
of. `ApplyDeviceGroupV2`'s update branch is repointed from
`UpdateDeviceGroupV1` to `UpdateDeviceGroupV2` — the branch that could not have
worked at all before this fix. `POST /v1/groups` and `GET`/`DELETE
/v1/groups/{groupId}` survive the withdrawal, so the package still creates and
deletes through v1.

**Both withdrawn paths still answer 200 on the wire**, probed in the same
session with the same 403 bogus-path control:

```
GET /securitycloud/v1/groups        -> HTTP 200  [{"name":"Default Group"}]
PUT /securitycloud/v1/groups/{id}   -> HTTP 200  {"id":"ad1cee93-…","name":"sdk-withdrawal-probe-v1"}
```

So the SDK is deliberately stricter than the gateway here, which is the v1942
rule applied rather than an accident. Worth noting `GET /v1/groups` returns a
bare array whose entries carry only `name` — no `id` — which is why the
withdrawn list's item type was never `Group`.

**The whole spec delta is those two withdrawals plus v2082's scope-parameter
migration.** Stripping the scope parameters leaves **zero** operations
differing across the five survivors, and zero schemas added, removed or
changed. `x-scope-types` goes `[tenant]` → `[tenant, environment]`, which
self-expired the `scopeTypes` config override: generation failed with *"delete
the config entry so the spec is the only source"* and the entry went. The
account trio is now the only user of that key.

### Device groups `/v2/{id}`: the rule deployed, and the v2 handler 404s (2026-09-04)

**The authorization story is over and the hold now rests on a service defect.**
The v2 `PUT` policy change has deployed: `PUT /v2/groups/{groupId}`
stopped answering `403 BAD_PERMISSIONS` and started answering a service-level
**`404 NOT_FOUND`**. First seen 2026-09-03 12:29Z on the JSC sandbox tenant;
**re-probed 2026-09-04 on a second Security Cloud tenant with a second
credential, against a group created seconds earlier, and it is the same.** That
run is the strongest form of the evidence so far, because it removes every
remaining explanation except the handler.

Environment credential on the UAT environment
(`<jsc-tenant-b>`, eu) — a **different** Security Cloud
tenant from the `<jsc-sandbox>` JSC sandbox every earlier probe used. One
invocation, throwaway group created and deleted inside it:

| request | result |
|---|---|
| `POST /securitycloud/v1/groups` | **201** `{"href":"/api/securitycloud/v1/groups/<probe-group-a>","id":"<probe-group-a>","name":"sdk-probe-1788514469"}` |
| `PUT /securitycloud/v2/groups/<probe-group-a>` | **404** `NOT_FOUND` / `"Not Found"`, `field: null` — **3/3**, traceIds `<trace-1>`, `<trace-2>`, `<trace-3>` |
| `GET /securitycloud/v1/groups/<probe-group-a>` (control) | **200** `{"id":"<probe-group-a>","name":"sdk-probe-1788514469"}` |
| `PUT /securitycloud/v1/groups/<probe-group-a>` (sibling-rule control) | **200**, renamed, and the rename read back |
| `GET /securitycloud/v2/groups` | **200** — lists `{"id":"<probe-group-a>","name":"sdk-probe-renamed-v1"}` |
| `GET /securitycloud/v2/groups/{id}` | **403** `BAD_PERMISSIONS` — undeclared verb, proves nothing |
| `PUT /securitycloud/v2/bogus-control/{id}` (unrouted control) | **403** `BAD_PERMISSIONS` |
| `GET /securitycloud/v9/groups` (unrouted control) | **403** `BAD_PERMISSIONS` |
| `DELETE /securitycloud/v1/groups/<probe-group-a>` (cleanup) | **204**, and `GET /v1/groups` back to `[{"name":"Default Group"}]` |

**What each control rules out.** The two bogus-path 403s establish that
`403 BAD_PERMISSIONS` is still this namespace's unrouted signature, so a 404 on
the v2 PUT means the request cleared OPA and reached the service. The v1 `PUT`
at 200 is the same-permission sibling rule — identical `tenantPermissions`
condition in the same rego file — so the credential satisfies the v2 rule by
construction. `GET /v2/groups` returning the group **by that exact id in the
same invocation** rules out the id being wrong or unknown to v2's own read path.
And the group was **created seconds earlier in the same invocation**, which
rules out stale state, replication lag, and anything about the group predating a
migration — the explanations a probe against a long-lived sandbox group could
not exclude.

**So: the v2 update handler cannot find a group its own list endpoint just
returned.** That is a defect in the Security Cloud devices service, not an
authorization gap, and the owner is no longer a policy-bundle rollout. Report upstream. ~~`securitycloud-devices` **stays held at v1897**~~ —
**superseded 2026-09-04: the handler was fixed and the hold lifted; see the
section above.** At the time of this probe, v1942 would have withdrawn
`PUT /v1/groups/{groupId}` — then the only device-group update that worked —
while its declared successor was broken. **Lift the hold when the v2
PUT answers 2xx**, not when it stops 403ing: that already happened and cost the
SDK nothing.

Two details worth keeping. `GET /v2/groups/{id}` and `DELETE /v2/groups/{id}`
are still 403 and still prove nothing — `#265` granted `PUT` alone and the spec
declares neither verb. And the create's `href` is `/api/securitycloud/v1/…`,
carrying an `/api` prefix the GA gateway root does not take, so it is not
callable as returned — the same shape as the App Installers `href` finding. Use
`id`. (`href` was populated here because curl sent no `Accept-Encoding`; through
the SDK it is nulled by response compression, recorded separately.)

### Device groups `/v2/{id}`: the rule landed on `main` 2026-09-02

**Update 2026-09-02: the rule now exists.** A policy change merged at 10:13:41Z
adding `PUT /api/securitycloud/v2/groups/{groupId}` is the tip of the policy's
`main`. It adds exactly one allow block to the Security Cloud devices policy,
taking it from six rules to seven: a `PUT` on that path, for an external M2M
token, requiring either `update:jsc:all` or `device-groups:update` on the
credential's tenant permissions.

Three things to hold onto. **It is `PUT` only** — `GET` and `DELETE` on the v2
item path still have no rule of any method, which is consistent with the spec
declaring neither, so their 403s continue to prove nothing. **The permission is
read from `tenantPermissions`**, matching the v1 rules, and is satisfied by
either `update:jsc:all` (legacy) or `device-groups:update` (capability-first) —
so a credential holding neither will still 403 after rollout, and that 403 will
be a capability gap rather than a missing rule. **A merged rule is not a deployed
one, and the gateway config cannot tell you when it is.** Nothing in the
gateway's API definitions needs to change — the prod Security Cloud product
already listens on `/api/securitycloud/` in all three regions, which routes the
v2 item path into this package — and the middleware-bundle hash recorded there is
a gateway-plugin version, **not** an OPA policy version. The policy bundle is
published by its own CI and rolled out by a separate service. So the wire is the
only oracle for whether it is live.

**Probed, and it is not live yet: still 403, 3/3, 2026-09-02 ~11:00Z**, JSC
sandbox tenant `<jsc-sandbox>` on eu, `PUT /securitycloud/v1/groups/{id}` → **200**
in the same invocation both times and the group unchanged afterwards
(`{"name":"API Demo Group"}` in, same out). v2 traceIds
`80005a5ea6c4ddeb68bad3892adf2d4c`, `0492550017943d37b9bb05664e16b5f6`,
`85d146551ee0628b6156997724610308`.

**This classifies the 403 from one credential, and the method is better than the
two-credential test.** `PUT /v1/groups/{groupId}` and
`PUT /v2/groups/{groupId}` declare the **identical** condition in the same rego
file — `is_external_m2m_token` plus `tenantPermissions` holding
`update:jsc:all` or `device-groups:update`. A credential that satisfies one
satisfies the other by construction, and this one demonstrably satisfies the v1
rule. So the v2 403 cannot be a capability gap: it is the deployed bundle
predating the v2 rule. **Prefer a same-permission sibling rule over two
credentials whenever the rego offers one** — it needs one token, one
invocation, and it cannot be confounded by a grant difference.

Two grants fall out of the same evidence, worth knowing before designing another
probe. The JSC sandbox credential holds the **capability-first** permissions
(`device-groups:read`, `device-groups:update`) and **not** the legacy
`read:jsc:all` / `update:jsc:all` wildcards: `GET /securitycloud/v1/groups` and
`GET /v2/groups` answer 200, and `GET /securitycloud/v1/activation-profiles`
reaches the service (`400 BAD_REQUEST`, "Required parameter 'origin' is not
present" — past OPA), while `GET /securitycloud/uem-connect/v1/connectors` is
**403 `BAD_PERMISSIONS`**. `read:jsc:all` would have allowed that connector list
outright, so its absence is proven, and `uem-connect:read` is absent too. The
2026-09-01 uem-connect probes recorded above must therefore have used a
different credential; **a `uem-connect:*` grant is a prerequisite for probing
`422 VENDOR_MISMATCH`.** Also confirmed in passing: `/api/securitycloud/…`
answers `404 page not found`, so the GA gateway takes no `/api` segment.

**Re-probed 2026-09-02 13:55Z and nothing has moved: still 403.** Same JSC
sandbox tenant `<jsc-sandbox>` on eu, same idempotent body read back from
`GET /v1/groups/{id}` and written unchanged, all in one invocation with
`GET /securitycloud/v2/groups?page-size=2` → **200** as the live-token control:

| request | result |
|---|---|
| `GET /securitycloud/v2/groups?page-size=2` (control) | **200**, `{"groups":[…]}` |
| `PUT /securitycloud/v2/groups/{real-id}` | **403** `BAD_PERMISSIONS`, `70136769181776170d0e85619bf1bd56` |
| `PUT /securitycloud/v2/groups/{bogus-uuid}` | **403** `BAD_PERMISSIONS`, `8bf721480e8b3ff98d1e371abb813653` |
| `PUT /securitycloud/v1/groups/{real-id}` (sibling-rule control) | **200**, `{"id":"d56a8e26…","name":"API Demo Group"}` |

That is **3h42m after the v2 rule merged** and the deployed bundle still predates
it, which sets a floor on the rollout lag rather than a defect: nothing in
either repo publishes a signal this one can read, so the wire stays the only
oracle. Note the bogus-uuid 403 is identical to the real-id 403 — OPA refuses
before the service resolves the id, which is why a real group is not needed to
detect the rollout and the acceptance test can keep asserting on either.

**The deprecated-endpoint deny draft moved, and the move removes the ordering
risk.** It is still a draft, but it was **rebased onto the current policy tip at
2026-09-02 13:22:43Z**, so the v2 `PUT` rule is now an ancestor of its head and
its own copy of the Security Cloud devices policy **retains the v2 `PUT` allow**
while deleting the v1 `GET`/`PUT` ones. So the draft can no longer deny the v1
update
without carrying the v2 successor in the same bundle — the sequence CLAUDE.md
warned about (v1 denied with no v2 successor) is now structurally excluded on
the merge path, not merely unlikely. Verify it stays that way on any later
force-push: an `is-ancestor` check of the v2 rule's commit against the draft's
head, plus a grep for
`"v2", "groups", groupId` in that file is the whole check.

This also clears the blocker #264 named in its own body: it removes the allow
blocks for `GET /v1/groups` and `PUT /v1/groups/{groupId}` among 155 rules across
21 files, and explicitly said it needed the v2 `PUT` rule to land first. It has.

Everything below predates that and is the record of the two-month absence.

The Security Cloud devices policy carries exactly six rules — `POST`/`GET /v1/groups`,
`GET /v2/groups`, and `GET`/`PUT`/`DELETE /v1/groups/{groupId}`. There is **no
`/v2/groups/{groupId}` rule of any method**, and grepping all 60+ remote branches
and all open PRs finds none pending. So this is not awaiting a rollout; it has not
been written. Watch that repo, not the specs and not tyk.

Wire-confirmed 2026-08-29 with an environment-scoped EU credential, v1 control in
the same invocation:

| request | result |
|---|---|
| `PUT /securitycloud/v2/groups/{real-id}` | **403**, repeated |
| `PUT /securitycloud/v2/groups/{bogus-uuid}` | **403**, 3/3 |
| `PUT /securitycloud/v1/groups/{real-id}` (control) | **200** with the `Group` body |
| `PUT /securitycloud/v1/groups/{bogus-uuid}` | `404 GROUP_NOT_FOUND`, `field: groupId` |

**`PUT` is the only verb that matters here, because it is the only item-level v2
verb the spec declares.** The device-groups spec splits the resource across
versions: `POST /v1/groups`, `GET /v1/groups/{groupId}` and
`DELETE /v1/groups/{groupId}` stay on v1, `GET /v2/groups` and
`PUT /v2/groups/{groupId}` are v2. `GET` and `DELETE` on `/v2/groups/{groupId}`
are **not declared in any build**, so their 403s are expected and prove nothing
about routing — earlier revisions of this section cited them as if they widened
the finding. They do not. The missing OPA rule is exactly one,
`PUT /v2/groups/{groupId}`, which is precisely the gap in
the Security Cloud devices policy's six.

`TestAcceptance_SecurityCloudUpdateDeviceGroupV2` asserts the 403 and **fails when
routing lands** — invert it then, and do not weaken it to a skip.

**Re-probed twice on 2026-09-01 with the JSC sandbox tenant `<jsc-sandbox>` on eu —
09:36 and 13:30, the second after v1981 published the Security Cloud specs to
`external/`. Nothing has moved either time, and the v1 write still works.** At
13:30 `PUT /securitycloud/v2/groups/{real-id}` → **403** twice (`<trace-4>`,
`<trace-5>`) with `PUT /v1/groups/{id}` → 200 and `DELETE /v1/groups/{id}` → 204
in the same invocation. Promotion of the specs to prod did not come with the OPA
rule. (`GET` and `DELETE` on the v2 item path were probed too and also 403, but
the spec declares neither, so those results carry no weight — see the note
above.)

**A third run classified the 403 from the wire alone, using two credentials
rather than two paths.** On the same real group, in one invocation with both
tokens proven live (`GET /securitycloud/v2/groups` → 200 on the JSC credential,
`GET /pro/v1/jamf-pro-version` → 200 on a `pro` one):

| request | JSC credential | `pro` credential |
|---|---|---|
| `PUT /securitycloud/v2/groups/{id}` (the declared successor) | 403 `ab3e25bf65c2fed35faa25588a7afe81` | 403 `5526799f5087c641aa8ea97881aab254` |
| `PUT /securitycloud/v1/groups/{id}` | **200**, rename applied | 403 `96faad136dcae9351590ce3961f369ad` |
| `GET /securitycloud/v2/groups/{id}` — undeclared | 403 `55fef538a4b2f0c81665dea059c9d7b0` | 403 `bbc5a3146958a8f3636b9ec865ee8d50` |
| `DELETE /securitycloud/v2/groups/{id}` — undeclared | 403 `584fd8ec537b1311a47fc502fd0a13b4` | 403 `78520b00290262f616d23d8e3fb268de` |

The v1 `PUT` **varies** by credential; the v2 `PUT` is **constant** across both. A
403 that varies is a capability grant, one constant across credentials is a
missing authorization rule — so `PUT /v2/groups/{groupId}` has no rule authored,
established from the wire without reading the policy at all. The
two sources now agree independently. The last two rows are the undeclared verbs,
included only to show they behave no differently; they are not part of the
argument.

The 09:36 sequence in full:

| request | result |
|---|---|
| `GET /securitycloud/v2/groups` (list, control) | **200**, the `{groups: []}` envelope |
| `POST /securitycloud/v1/groups` | **201** `{href, id, name}` |
| `GET /securitycloud/v1/groups/{real-id}` (control) | **200** |
| `PUT /securitycloud/v2/groups/{real-id}` | **403** `BAD_PERMISSIONS`, 3/3 |
| `PUT /securitycloud/v2/groups/{bogus-uuid}` | **403** `BAD_PERMISSIONS` |
| `GET /securitycloud/v2/groups/{real-id}` | **403** `BAD_PERMISSIONS` |
| `PUT /securitycloud/v1/groups/{real-id}` | **200**, body carries the new name |
| `GET /securitycloud/v1/groups/{real-id}` (read-back) | **200**, rename persisted |
| `DELETE /securitycloud/v1/groups/{real-id}` | **204**, then GET → 404 |

Two things this pins down. The 403 is **not** id-shaped or permission-shaped — a
bogus uuid gets the same answer as a real one, and the same credential drives the
v1 write to 200 in the same invocation, so it is the unrouted-path tell, not a
capability gap. And **no `/v2/groups/{groupId}` verb is routed**: the `GET` fails
the same way the `PUT` does, matching the policy having no
rule for that path at all.

**The v1 PUT's own `Link` header names a third URL shape, and it is unrouted
too.** The 200 response carries `deprecation: @1787616000` (2026-08-25) and
`link: </v2/customers/{tenantId}/groups/{groupId}>; rel="successor-version"` —
neither the path the spec's `x-successor-endpoint` names
(`PUT /v2/groups/{groupId}`) nor a published path at all. Probed with the tenant
header: **403 `BAD_PERMISSIONS`**. So the runtime header and the spec disagree
about the successor and both candidates are refused, while the deprecated call
works.

**Scope isolation: the `/customers/{tenantId}/` segment is inert, and the two
failure modes are distinguishable.** Repeating the v2 probes with `X-Tenant-Id`
*removed* returns **`400 REQUEST_CONTEXT_NOT_PROVIDED`** — for the path-scoped
form as well as the bare one — so the gateway does not read the tenant from the
path and the segment contributes nothing. That rules out "path scoping was
retired" as an explanation for the successor path's 403. Keep the pair straight
when diagnosing:

| tell | meaning |
|---|---|
| `400 REQUEST_CONTEXT_NOT_PROVIDED` | no scope header on the request |
| `403 BAD_PERMISSIONS`, constant across credentials and ids | path not routed |

One more for the same team: `POST /securitycloud/v1/groups` returns
`href: "/api/securitycloud/v1/groups/{id}"` — an `/api` prefix the GA gateway
does not serve, so the href is not directly followable.

**~~v1942 would have removed the only working device-group update and kept the
broken one, so `securitycloud-devices` is held at v1897.~~ — the v2 update was
fixed on 2026-09-04 and the hold lifted; the withdrawal is now taken.** The
build withdrew
`PUT /v1/groups/{groupId}` — the call that answers 200 above — which would have left
the unrouted v2 PUT as the package's sole update method and repointed
`ApplyDeviceGroupV2` onto it, killing its update branch. The removal was taken and
then reverted on that evidence: `ListDeviceGroupsV1`, `UpdateDeviceGroupV1`, their
resolver and both Applies all remain, and this probe's v1 *write* control remains
available. Take the removal once the v2 rule is authored, not before.

**Fourth re-probe, 2026-09-01 17:1x on the JSC sandbox `<jsc-sandbox>`/eu. Nothing
has moved, and the picture upstream got worse.** With
`GET /securitycloud/v2/groups` → 200 as the control in the same invocation, on a
group minted for the probe (`POST /securitycloud/v1/groups` → 201
`<probe-group-b>`):

| request | result |
|---|---|
| `PUT /securitycloud/v2/groups/{real-id}` | **403** `BAD_PERMISSIONS`, twice (`<trace-6>`, `<trace-7>`) |
| `PUT /securitycloud/v2/groups/{bogus-uuid}` | **403** `BAD_PERMISSIONS` (`<trace-8>`) — same answer as a real id |
| `PUT /securitycloud/v1/groups/{real-id}` (control) | **200**, `{id, name}` with the new name |
| `GET /securitycloud/v1/groups/{real-id}` (read-back) | **200**, rename persisted |
| `DELETE /securitycloud/v1/groups/{real-id}` | **204**, then `GET` → `404 GROUP_NOT_FOUND` `field: groupId` |

Tenant left clean — the group list is the same 8 entries before and after.
The Security Cloud devices policy on its `main` still carries exactly the same
six rules, and that `main` is unmoved, so nothing has been authored.

**Two open policy changes now look like they bear on this, and only one of them
does.**

- **A change adding policies for `DELETE device-enrollments/{id}` and
  `GET v2/groups/{id}` (open, 2026-09-01) is not Security Cloud.** Its
  `v2/groups/{groupId}` rule is for `/ui/jamfpro/v2/groups/{groupId}`, in the
  Jamf Pro **UI** namespace's policy. It touches four files, none of them the
  Security Cloud policy. A title search for `v2/groups` finds it and means
  nothing here; check the file path, not the title.
- **A change denying manifest-listed deprecated endpoints at the external
  gateway (draft, 2026-09-01) would remove the working update outright.** It
  deletes the `GET /api/securitycloud/v1/groups` and
  `PUT /api/securitycloud/v1/groups/{groupId}` allow blocks from the Security
  Cloud devices policy, leaving four rules — `POST /v1/groups`,
  `GET /v2/groups`, `GET /v1/groups/{groupId}`, `DELETE /v1/groups/{groupId}` —
  and **adds no `PUT /v2/groups/{groupId}` rule**. So if it merges and deploys as
  drafted, device groups become create/read/delete-only: the v1 update is denied
  and the declared v2 successor is still unauthored. **This is the enforcement
  half of v1942's spec filter arriving without the successor rule that filter
  presupposed** — report it before it merges. It also means the
  `securitycloud-devices` hold stops protecting the capability at that point: the
  SDK would keep a method the gateway refuses, which is the honest state but not a
  working update.

That draft is also the deny half of v1942's `capi` withdrawals — it strips
`GET /api/proclassic/computers`, `/computers/subset/basic`, and `GET`/`PUT`
`/computers/id/{computerid}` from the Classic computers policy. It does **not**
touch the twelve alternate-identifier rules v1988 deleted from the spec; all twelve
remain in the branch's version of that file. It was opened at 14:09 and the v1988
bundle generated at 14:15, so the policy side has not caught up with the newer
removal yet. Re-check both when it moves out of draft.

Two methodological warnings from this probe. The first attempt returned **500 on
both v1 and v2**, which reads as "v2 is routed and merely faulting" — the opposite
of the truth; repeating each request 3–4 times showed the steady state. And a
**pro** credential answers 403 on `/securitycloud/v1/groups` *and* `/v2/groups`
alike, so a routing probe on the wrong credential set concludes "still unrouted"
no matter what the gateway is doing.

### Report upstream: the DNS zone operations carry `ztna:*`

The v1559 split gave `search-domains` and `custom-hostname-mappings` — in the same
spec — their own privilege families, so `/v1/dns/zones` carrying `ztna:read`,
`ztna:create`, `ztna:update` and `ztna:delete` reads like a copy-paste rather than
a decision. It may be deliberate (DNS zones being part of the ZTNA capability) but
nothing in the spec says so, and a customer granting `ztna:*` to manage DNS zones
is surprising either way. **The SDK reports what the spec says; do not "correct" it
locally.**

Note these are not gateway scopes: neither the old `*:jsc:all` names nor the new
ones appear anywhere in the gateway's API definitions, which carry only a
product-level `securitycloud-product` scope. Per-privilege checks live in the
authorization service and the Jamf Account permissions model, so the gateway
config cannot answer "is this live" for a privilege rename. The wire can.

### `href` is nulled by response compression

`ZoneRef.href` and `CreateResponse.href` are `required` and *are* sent — but only
when the response is uncompressed. Ask for `Accept-Encoding: gzip` and the same
request returns `"href": null` **and drops the `Location` header**; identity, `br`
and no-header all return both. Deterministic 12/12 each way.

Root cause: the backend never sends `href` at all; the gateway's
`href-injection` plugin synthesises it, and bails out early when the response
carries a `Content-Encoding` other than `identity`, logging *"unsupported
Content-Encoding %q on POST 201; leaving response unchanged"*. Go's `net/http`
adds `Accept-Encoding: gzip` to every request, so **no Go caller can ever see
`href`** and only `id` is usable. Report it as "the injection plugin cannot
rewrite a compressed body", not as "the gateway nulls href".

`assertCreateHrefEmpty` pins the emptiness so the suite **fails when this is
fixed**, rather than silently continuing to assume it.

This is also the cautionary tale for treating SDK-mediated observation as wire
truth: the long-standing note that "the server sends only `id`" was only ever
observed through this SDK. AI Governance is **not** affected — it emits `href`
itself, verified with both `--compressed` and `identity`.

### ZTNA

- **`vendor` is enum-validated and case-sensitive**, and an invalid value returns
  `400 INVALID_FIELD` with body `"Request body is missing or malformed."` and
  **no `field`** — enum coercion fails during deserialisation, before per-field
  validation. An invalid `keyExchange` behaves identically. This is the strongest
  case in the SDK for generated constants: the failure is unattributed. Unknown
  *properties*, by contrast, are silently ignored at every level.
- `ConnectionConfigRightRequest`'s own description contradicts its enum, naming
  lowercase `cisco`, `strongSwan`, `juniper`; the enum says `Cisco`/`Juniper` and
  lowercase gets the unattributed 400 above. **Follow the constants, not the prose.**
- **`left` and `right` differ in both range and cardinality.** `ipsec.left.subnets`
  must be a private range (`10/8` /8–/30, `172.16/12` /12–/30, `192.168/16`
  /16–/30) — the spec's own `0.0.0.0/0` examples are rejected — and takes
  **exactly one** subnet; `right.subnets` accepts public ranges and **many**.
  Nothing explains why. Note the deep IPSec checks do not run while a required
  top-level field is missing, so a left-cardinality probe needs an otherwise-valid
  request.
- `dedicatedIps.enabled: true` is mutually exclusive with `ipsec`, and a gateway
  must be one or the other. `dedicatedIps: {enabled: true}` with no `ipsec` is the
  cheapest throwaway gateway — no subnets, vendor or PSK needed.
- `auth` and `left.vendor` are accepted and silently ignored on write, reading
  back as `"psk"` and `null`.
- **`ipsec: null` on PATCH returns `400 IPSEC_REMOVAL_NOT_SUPPORTED`**, and is
  unreachable from Go either way (`*GatewayIpSecPatchRequest` with `,omitempty`).
  `IPSEC_SECRET_CLEAR_NOT_SUPPORTED` fires for `left.secret: null` and does carry
  a `field`.
- Omitting `left.secret` on PATCH preserves the existing PSK — the documented way
  to patch anything else about the tunnel.
- **Two error field paths map to nothing in the schema:** a missing `tenantIds` is
  reported as `field: "customerIds"`, and an array violation as
  `field: "ipsec.left.subnets[].<iterable element>"`. Both are internal Bean
  Validation names leaking. Any consumer doing attribute-level diagnostics off
  `FieldErrors()` needs a documented fall-through for unmappable keys, and this is
  the concrete case proving it is not hypothetical.
- **`recoveryDelayInSec` is required on create for every routing strategy**, even
  `RANDOM`/`NEAREST` whose prose says it is *ignored* — "ignored" describes the
  semantic, not whether you must supply it. Value must be one of
  `300, 1800, 3600, 10800, 28800`; `0` — the Go zero value a caller gets by
  forgetting the field — is rejected. Unlike `vendor`, this rejection *is*
  attributed. PATCH enforces the same set and rejects `null`; omitting the field
  leaves the stored value untouched.
- **Field validation runs before business rules.** A create carrying *shared*
  gateway IDs and a legal delay reaches `422 SHARED_GATEWAY_MEMBER`; the same
  request with an illegal delay stops at `400` first.
  `TestAcceptance_SecurityCloudZtnaGroupedGatewayRecoveryDelay` exploits exactly
  this to pin the whole matrix without provisioning anything.
- `GatewayContact.email`: the spec's regex requires a dot in the domain; the
  server uses Bean Validation's `@Email`, which does not, so `user@localhost` is
  accepted on the wire and rejected by the spec. **The spec is stricter than the
  server** — do not trust the pattern.
- `App.name` is `required` *and* `nullable`: an app created from a
  `predefinedAppId` inherits its name and returns `name: null`. This is why
  `ResolveZtnaAppV1ByName` cannot reach such apps.
- `App.routing.type` is `CUSTOM` or `DIRECT` only. `categoryName` validates
  against the **`displayName`** of the tenant's own category list, not a fixed
  enum, and an unknown value is `409 MISSING_CATEGORY_NAME` — a state conflict,
  not a malformed request.

### UEM Connect

- **`authStrategy` is required and its absence is a 500** (`500 INTERNAL_ERROR`,
  stable across repeats, re-verified 2026-08-31), not a validation error. Supply
  it and a request without credentials returns a proper `422 VALIDATION_FAILED`.
  A request built from the published spec alone could only ever fail, which is
  why `authStrategy`, `tenantId` and `deviceSyncAuth` were patched in — **until
  v1882, which declares all three** on its new `JamfProConnectorCreateRequest`
  and let the request-side patches go.
- **The 500 is no longer reachable through the typed request, and that is the
  point.** v1882 makes `authStrategy` required, so it generates as a non-pointer
  `string` and absence cannot be expressed. What a forgetful caller now sends is
  the empty string, which the enum coercion refuses properly:
  `422 "Cannot coerce empty String (\"\") to JamfProAuthStrategy"`, field
  unattributed (2026-08-31). Required-ness converts an unactionable 500 into a
  diagnosable 422.
- **Deserialization and field validation run ahead of the singleton pre-check**
  (2026-08-31). An unknown `vendor` is `422` where a well-formed request is
  `409`. This is what makes field-level probing possible at all on a tenant that
  already holds a connector, and every UEM Connect create subtest depends on it.
- **`url` is not required for `M2M`, though v1882 lists it in the variant's
  `required` set.** Omitted *and* empty-string both clear field validation and
  reach the 409; a connector created with `url` absent reads back carrying the
  URL the server derived from the named tenant (`https://<pro-tenant>.jamfcloud.com`
  from tenant `<uem-tenant-id>`, 2026-08-31). That is what makes the generated
  non-pointer `URL string` safe — an M2M caller who never sets it sends
  `"url": ""` and is accepted. For the credential strategies `url` genuinely is
  required: `JAMF_PRO_OAUTH` without one is `422 ": invalid auth configuration
  for Jamf PRO"`, unattributed. **Report upstream:** the flat
  `required: [vendor, url, authStrategy]` cannot express a per-strategy
  requirement and is wrong for one of the three.
- **v1882 claims `tenantId` is never echoed back; the wire echoes it.** The
  schema prose says write-only fields "are never echoed back in any response",
  but a GET on an `M2M`-created connector returns
  `"tenantId": "<uem-tenant-id>"` (2026-08-31, re-confirming
  2026-08-28). The marker itself is on the *request* schema and so is harmless,
  but the prose is false and `ConnectorConfig.tenantId` stays patched — it is the
  only field distinguishing an M2M connector from an OAuth one, since
  `authStrategy` reads back as `JAMF_PRO_OAUTH` either way. **Report upstream.**
- **`additionalProperties: false` is not enforced.** An unknown property on a
  `JAMF_PRO` create reaches the 409 (2026-08-31). The spec is stricter than the
  server; harmless for the SDK, which sends no unknown fields.
- **Three response fields are still undeclared anywhere**, observed on an
  `M2M`-created Jamf Pro connector (2026-08-31): `tokenAuthenticationSupported`
  (`true`), `uemRiskStateExtAttrs` (`null`) and `deployedProfiles` (`null`). Only
  the first is typeable from the observation — a null column proves nothing about
  its type — so none is patched in yet. **Report upstream.**
- **Two usable strategies for a Jamf Pro connector, needing different fields.**
  `JAMF_PRO_OAUTH` takes `deviceSyncAuth.clientId`/`.clientSecret` for an API
  integration the caller created themselves, plus the instance `url`. **`M2M`
  takes `tenantId` and no credentials at all** — Jamf Security Cloud provisions
  its own role and integration ("JSC Connector") on that tenant, and `url` is
  ignored. Missing `tenantId` under M2M is `422 "tenantId: must not be null"`.
  This is what keeps the create path testable now that the SDK can no longer mint
  a Pro credential. Both strategies, and `BASIC`, are declared upstream as of
  v1882 and agree with what was probed.
- **`authStrategy` is a provisioning instruction, not stored state:** a connector
  created with `M2M` reads back as `JAMF_PRO_OAUTH`. It does not round-trip.
- **A tenant may hold exactly one connector, whatever its vendor.** A complete,
  correct request answers `409 CONNECTOR_CONFIG_ALREADY_EXISTS` — the message says
  "incompatible UEM vendor" but INTUNE and JAMF_PRO are refused identically, and
  the check fires *before* credential validation, so bogus credentials give the
  same 409. Consequence: the create path is exercisable on a tenant that already
  has a connector, reaching the singleton pre-check without provisioning anything.
- **This service has a server-side oracle for its vendor enum**, unlike ZTNA. A
  recognised vendor reaches field validation (`emmPassword: must not be null`)
  while an unrecognised one fails Jackson subtype resolution first *and prints the
  whole accepted set*: `known type ids = [AIRWATCH, GOOGLE, INTUNE, JAMF_PRO,
  JAMF_SCHOOL, MAAS360, MOBILEIRONCLOUD, MOBILEIRONCORE, WIZY, XENMOBILE,
  EmmServerConfig]` — less `EmmServerConfig`, which is Jackson's base-class name
  leaking. Do not generalise ZTNA's unhelpfulness to the rest of Security Cloud.
- Secrets are genuinely write-only: a read returns only `clientId`, `username`
  and an `empty` flag. Combined with the singleton rule, that is why a
  credential-bearing connector cannot be deleted and recreated, and why every
  other write in the family needs a tenant whose *only* connector is disposable.
- **An `M2M` connector is the disposable one, and that unblocks the write
  suite.** It is recreatable from `tenantId` alone — no secret to lose — so
  unlike a credential-bearing connector it can be deleted and remade at will.
  The JSC sandbox tenant `<jsc-sandbox>` now holds exactly such a connector
  (`<connector-id>`, `JAMF_PRO`/`M2M` against
  `<pro-tenant>.jamfcloud.com`), created 2026-08-31 in place of the MaaS360 one that
  was there before. So `TestAcceptance_SecurityCloudUemConnectWrites`, whose skip
  reason is that the tenant's connector is unrestorable, is now stale: enablement,
  the sync-settings full-replacement round-trip, trigger/cancel sync and the
  activation-profile deploy are all reachable. Note the deletion must also clear
  the "JSC Connector" API role and integration `M2M` provisions on the Jamf Pro
  side, which the SDK cannot do.
- `EmailMapping`'s `CUSTOM` type returns an extra `fieldName` naming the UEM
  attribute to read, **deliberately undocumented** because ADG-125 requires every
  documented field to be present in every response. The transport decodes
  leniently so nothing breaks, but `fieldName` is unreachable from Go. Worth
  reporting: a documentation policy is costing generated clients a real field.
- **v1981 completed the per-vendor create split and moved the spec to
  `external/` (2026-09-01).** The generic `ConnectorCreateRequest` is gone; all
  ten vendors now have their own typed create schema and
  `ConnectorCreateRequestBody`'s discriminator mapping is 1:1, which the
  generator handles correctly — ten distinct variant fields, ten switch cases,
  no dedup collapsing anything (the v1882 fix holding under a different shape).
  `additionalProperties` flipped `false` → `true` on `JamfProConnectorCreateRequest`
  and `JamfProCredentials`, and `url` gained `minLength: 1`.

  **Only the `JAMF_PRO` variant is wire-verified.** The nine others are
  documentation as of v1981 and nothing here has exercised them: the JSC sandbox
  tenant has no connector and creating one provisions an API role on the UEM side
  the SDK cannot remove. Their required-field sets are upstream's claim. The
  new enums — `CitrixCloudOauthConfigRegion`
  (`ASIA_PACIFIC`/`EU`/`USA`/`JAPAN`) and
  `XenMobileConnectorCreateRequestAuthStrategy`
  (`USERNAME_PASSWORD`/`CITRIX_CLOUD_ADMIN`/`CITRIX_CLOUD_ADMIN_OAUTH`) — are
  unverified for the same reason.

  Also note the spec is now sourced from `external/uem-connect` rather than
  `internal/stage/uem-connect`. Content is identical; what changes is that
  `api/securitycloud_uem_connect_api.json` stops advertising the stage host and
  an `(STAGE)` title.
- **v1958 constrained the two sync-interval fields, redefined one of them, and
  none of it could be probed (2026-09-01).** `refreshRateMinutes` went
  `minimum: 1` → `minimum: 60, maximum: 1440` with enum
  `60, 120, 240, 480, 720, 1440`; `deviceUnmanagedThreshold` gained enum
  `0, 1, 3, 5, 7, 14`. Both sit on `SyncSettings` (PUT body) and
  `ConnectorConfig` (response), and the generated diff is godoc only — numeric
  enums become `Allowed values:` lines, constants are emitted for string enums
  only.

  The redefinition matters more than the constraint:
  `deviceUnmanagedThreshold` was *consecutive syncs absent, `0` disables the
  grace period*; it is now *days since last check-in, `0` uses the platform
  default of 3 days*. The unit changed and `0` flipped from off to default-on, so
  a caller who sent `0` to disable the behaviour now gets a 3-day threshold. The
  spec also newly claims the field is **not applicable to `JAMF_PRO`** — silently
  ignored for that vendor.

  **Both are now wire-verified — create a connector, do not try to shortcut it.**
  (**Superseded on the ordering point, 2026-09-02** — field validation is now
  observed to run *before* resource resolution on this PUT, so the trick does
  work; see the v2005 entry below for the table. The rest of this bullet stands.)
  The doomed-request trick does not work here: five PUTs to a bogus `configId`
  carrying in-enum (`1440`, `3`), out-of-enum (`90`, `2`) and below-minimum (`1`)
  values all returned the identical `404 NOT_FOUND` "Config with ID … doesn't
  exist" with `GET /connectors` → 200 as the control. **Resource resolution runs
  before field validation on this PUT**, so a bogus id reaches no validator — the
  reverse of the ordering that makes the technique work elsewhere. The only route
  is a real connector, and creating one is cheap (below). Probed 2026-09-01 on
  the JSC sandbox against a freshly created `JAMF_PRO`/`M2M` connector:

  **`deviceUnmanagedThreshold` is silently ignored for `JAMF_PRO` — confirmed.**
  PUT sync-settings carrying `3`, `7`, `14`, `1` and `0` each answered **204**,
  and the readback was **`0` every time**. A freshly created connector starts at
  `0`. So the v1958 godoc is right, and the field is inert for this vendor.

  This **refutes an earlier probe** (2026-08-28) that recorded it as stored on
  create, reset to `0` when omitted, and accepting `-1`. The service changed
  between those dates. The consequence downstream was severe rather than
  cosmetic: `terraform-provider-jamfplatform` defaulted the attribute to `3` and
  sent it, so *every* create failed with "Provider produced inconsistent result
  after apply" — fixed in its PR #358 by making the attribute Computed and not
  sending it. Treat a stored-value claim about this field as stale unless it
  carries a date after 2026-09-01.

  **`refreshRateMinutes` enforces the enum — confirmed.** `60` and `1440` → 204.
  `360`, `59`, `1`, `100000` and `0` → **422 `VALIDATION_FAILED`**. So the
  `minimum: 60` / `maximum: 1440` plus enum from v1958 is live, and the older
  "no ceiling, 100000 accepted" observation is dead.

  **The 422 leaks the accepted set in `description` and leaves `field` null:**
  `"Invalid refreshRateMinutes: 360. Allowed values: 60, 120, 240, 480, 720, 1440"`,
  `field: null`. Same shape as uem-connect leaking Jackson's own message
  elsewhere — the useful content is in the prose, not the structured fields, so
  `FieldErrors()` gets nothing here.

  **`M2M` create self-provisions — confirmed, and it leaks.** `POST /connectors`
  with `{vendor: JAMF_PRO, authStrategy: M2M, url, tenantId}` → **201**. The
  readback shows `authStrategy` flipped to `JAMF_PRO_OAUTH`, `connected: true`,
  `uemVersion` resolved to the live Jamf Pro version, and a
  `deviceSyncAuth.clientId` Jamf Security Cloud minted for itself. `tenantId` is
  returned despite the spec calling it write-only, which is why the SDK patches
  it back into `ConnectorConfig`. `DELETE` → 204 and the list returns to
  `totalCount: 0`.

  **But the Jamf Pro side is not cleaned up, and it accumulates.** Each create
  provisions an API integration on the target Jamf Pro instance named
  `JSC Connector`, and the connector DELETE does **not** remove it. Verified
  2026-09-01 with a control: immediately after deleting the connector,
  `GET /pro/v1/api-integrations/2438` still returned `200` for the integration
  whose `clientId` matched the connector's own `deviceSyncAuth.clientId`, still
  `enabled: true`. The tenant carried **97 `JSC Connector` integrations against
  zero live connectors** — 88% of all 110 integrations on the instance — with the
  display names degenerating to `JSC Connector (10) (96)` as the uniquifier
  recursed. One shared API role (`JSC Connector`, id 2174) serves all of them.
  This is worth reporting upstream: 97 enabled OAuth client credentials with no
  owner is a security finding, not untidiness. Delete them by hand from the Pro
  side; the SDK has no way to correlate an integration back to a connector once
  the connector is gone.

- **v1942's `uemGroups` documentation is upstream's claim, not wire truth
  (2026-09-01).** It is the only substantive v1942 change the SDK took, and it is
  doc-only, but it asserts four behaviours nothing here has probed: that
  `GroupMapping.emmGroupId` **requires** the `computer_<id>` / `mobile_<id>`
  prefix for Jamf Pro and rejects a bare ID; that
  `ActivationProfileDeployRequest.uemGroups` accepts a bare numeric ID as well;
  that a present prefix must match the device type the `platform` deploys to; and
  that scoping is **additive** — the IDs merge into the configuration profile's
  existing scope, so a deploy can widen but never narrow or clear it, and an
  omitted or empty array leaves the existing scope untouched rather than meaning
  "all groups". The last is the one that would bite a caller who read the old
  wording ("If omitted or empty, deploys to all UEM groups"), so it is worth
  confirming against the sandbox connector above before a consumer relies on it.
  The same text sends callers to `GET /v1/mobile-device-groups`, which v1942
  deleted from `jpapi` in the same build.

- **v2005 is uem-connect only, and it is documentation plus declared error
  responses (2026-09-02).** Zero operations added or removed, zero schemas added
  or removed, and no semantic change to any operation outside its `responses`
  map: every one of the twelve operations gained a `406`, and the four that carry
  a request body also gained a `415`, with two new `components.responses` entries
  (`NotAcceptable`, `UnsupportedMediaType`) behind them. The generated Go diff is
  **four lines of godoc on `SyncSettings.Vendor`** — method comments are built
  from the operation `summary`, not its `description`, so the rewritten
  `updateSyncSettings` prose reaches no method. `internal/stage/uem-connect` took
  a byte-identical delta, and `internal/dev` agrees op-for-op (12/12) and carries
  the same new responses, so this is not an environment rollout. `_permissions`
  was byte-identical in the same bundle and the prod rollup's path count did not
  move (802).

  Two of the three claims cost the SDK nothing. `415` cannot be reached through
  the generated methods at all: every body-bearing uem-connect operation goes
  through `DoWithContentType(..., "application/json", ...)`, so the header is
  always the one the server wants. `406` likewise — the transport never sends a
  restrictive `Accept`.

  **All three claims were probed on 2026-09-02 and all three are real — with one
  spec/wire disagreement on top.** The probe needed a *third* credential: see the
  credential note at the end. The connector was a pre-existing live
  `JAMF_PRO` one on the JSC (`6a98020c4d55188d25835124`,
  `connected: true`), so nothing was minted and nothing accumulated on the Jamf
  Pro side.

  **`422 VENDOR_MISMATCH` is enforced, atomic, and unattributed.** `PUT
  sync-settings` on the real connector with `vendor: "INTUNE"` and every other
  field set to the connector's current value → **422**,
  `code: VENDOR_MISMATCH`, `field: null`, description
  `"vendor 'INTUNE' in request body does not match stored vendor 'JAMF_PRO'"`.
  The readback immediately after was byte-identical to the readback before, so
  the request is rejected whole rather than partially applied, and the same body
  with `vendor: "JAMF_PRO"` answered **204** as the control with the readback
  again unchanged. Note `field` is null, so the vendor names live only in the
  prose, the same pattern as the `refreshRateMinutes` enum message — and
  `FieldErrors()` does **not** come back empty for a null field, it returns the
  message keyed on `""`. An assertion that the map is empty fails; assert that no
  *named* field is attributed.

  **The sandbox connector is shared and someone else edits it.** Between one
  readback and the next, minutes apart with only rejected writes in between,
  `refreshRateMinutes` moved 1440 → 720 and `groupSettings.groupMappings` went
  from `[]` to `[{emmGroupId: mobile_225, wanderaGroupId: d56a8e26…}]`. So a
  UEM Connect test must not assert equality on fields its own request did not
  touch, and a *successful* full-replacement PUT built from a stale read will
  silently discard a concurrent operator's work — which is the strongest argument
  for keeping the remaining write tests behind their skip.

  **`415` is enforced and it precedes everything.** `PUT sync-settings` against a
  **bogus** `configId` with `Content-Type: text/plain` → **415**,
  `code: UNSUPPORTED_MEDIA_TYPE`, `field: null`. So the media-type check runs
  before resource resolution, which makes it the one claim in this build that is
  probeable with no fixture at all.

  **`406` is enforced, but the spec is wrong about what the operation produces.**
  `Accept: application/pdf`, `text/csv` and `image/png, application/pdf` each
  answered **406** `code: NOT_ACCEPTABLE` on `GET /connectors`. (That probe used
  only the collection `GET`, which is why it read as a first-class check; v2018
  below establishes that `406` is decided at response-serialization time and is
  the *last* thing in the pipeline.) But
  **`Accept: application/xml` answers 200 with an XML body** — `<ConnectorListResult>…`
  on the collection and `<JamfProConnectorConfig>…` on `GET sync-settings` —
  while the spec's new `NotAcceptable` text says the operation "only produces
  `application/json`". uem-connect has Jackson's XML converter registered and its
  own spec does not know. **Report upstream.** The SDK is not exposed: it never
  sets `Accept`, so it always gets JSON — but `WithHeaders` does not reserve
  `Accept`, so a caller or a reverse proxy that sets `application/xml` would feed
  XML to `json.Unmarshal` and fail at the decode rather than silently. Worth
  knowing that the *sibling* APIs behave differently: `GET /securitycloud/v1/groups`
  **does** 406 on `application/xml`, and does it with the legacy error envelope
  (`{messageKey, message, error, logref, statusCode}`) rather than the
  `{httpStatus, traceId, errors[]}` shape uem-connect uses — so the negotiation
  layer is per-service, not gateway-wide.

  **The recorded validation ordering on this PUT is wrong, and it is now the
  useful direction.** The 2026-09-01 note above says resource resolution runs
  *before* field validation, on the strength of five bogus-`configId` PUTs all
  answering `404`. Re-probed 2026-09-02, that is not what happens:

  | body | `configId` | result |
  |---|---|---|
  | `{"vendor":"JAMF_PRO"}` | bogus | **422** `VALIDATION_FAILED` ×2, `field: autoDeviceDeletion`, `field: deviceFieldMappings` |
  | `{"vendor":"JAMF_PRO","refreshRateMinutes":90}` | bogus | **422** `VALIDATION_FAILED`, `field: null`, "Invalid refreshRateMinutes: 90. Allowed values: 60, 120, 240, 480, 720, 1440" |
  | complete valid body, `vendor: JAMF_PRO` | bogus | **404** `NOT_FOUND`, "Config with ID … doesn't exist" |
  | complete valid body, `vendor: INTUNE` | bogus | **404** `NOT_FOUND` |

  So the real order is **media type → body validation → resource resolution →
  vendor match**, and it is self-consistent: an invalid body never reaches the
  lookup, a valid one does. **The doomed-request trick therefore works on this
  PUT after all** — every field constraint on `SyncSettings` is reachable with a
  bogus `configId` and no connector — while `VENDOR_MISMATCH` alone sits past the
  lookup and needs a real one. Whether the service changed between the two dates
  or the earlier probe sent complete bodies cannot be settled from here; treat
  the earlier "resolution first" claim as superseded and the table above as
  current.

  Two smaller facts from the same pass. The PUT's required set is
  `vendor`, `autoDeviceDeletion`, `deviceFieldMappings` — exactly as the spec
  declares — and **validation short-circuits**: adding an out-of-enum
  `refreshRateMinutes` to a body missing both required objects reported *only*
  the enum failure, suppressing the two not-null failures, so a caller fixing
  errors one 422 at a time will not see them all at once.

  **The credential matters more than the tenant here.** Three credentials, all on
  eu, two of them on the same JSC `<jsc-sandbox>`:

  | credential | `securitycloud` device-groups | `uem-connect` |
  |---|---|---|
  | Platform/`pro` (eu) | 403 | 403 |
  | JSC sandbox (`<jsc-tenant-c>`) | 200 (`device-groups:*`) | **403** |
  | older JSC (`<jsc-tenant-d>`) | 200 | **200** |

  So `uem-connect` is a separate capability from `device-groups`, neither
  credential holds the legacy `read:jsc:all` wildcard that would cover both, and
  **the connector that this section's earlier entries describe is visible only to
  the third credential** — which is why the tenant looked like it had none. Any
  future uem-connect probe needs that one. Both tokens are opaque, so the rego's
  permission sets in
  the gateway's uem-connect policy are the only way to
  read a grant back.

- **v2018 is `uem-connect` only, and it takes `406` back off seven of the twelve
  operations (2026-09-02).** Every other file outside `internal/dev` is
  byte-identical to v2005 — `capi`, the three account specs and
  `_permissions/{routes,scopes}.yaml` included — so the only other diffs were the
  manifest and the two unified rollups, whose path counts did not move. Zero
  operations, zero schemas, zero prose changes, `415` untouched at four. The
  whole diff is 21 lines: `406` deleted from the seven operations that answer
  204/202, kept on exactly the five that write a 2xx response body (`GET
  /connectors`, `GET /connectors/{id}`, `GET …/sync-settings`, `GET …/sync/runs`
  and `POST /connectors` → 201). `internal/stage` took a byte-identical delta and
  `internal/dev` agrees op-for-op (5/12 both sides), so this is not an
  environment rollout. Generated diff: 21 deletions in
  `api/securitycloud_uem_connect_api.json`, **zero Go** —
  `components.responses.NotAcceptable` survives, still referenced five times —
  and the `api/`-fallback regen reproduced the identical single diff, so CI
  agrees.

  **The removal is correct, and the reason is that `406` sits at the *end* of the
  pipeline rather than the start.** It is Spring's message-converter selection at
  write time, so it can only fire once the handler has a body to serialize.
  Probed with `Accept: application/pdf` and the connector-bearing JSC
  tenant, control (`GET /connectors`, no `Accept`) 200 in the same invocation:

  | request | result |
  |---|---|
  | `GET /connectors`, `Accept: application/pdf` | **406** `NOT_ACCEPTABLE`, `field: null`, "No acceptable representation available" |
  | `GET …/{real}/sync-settings`, same `Accept` | **406** `NOT_ACCEPTABLE` |
  | `GET /connectors/{bogus}`, same `Accept` | **404** `NOT_FOUND` — negotiation not reached |
  | `GET …/{bogus}/sync-settings`, same `Accept` | **404** `NOT_FOUND` |
  | `POST /connectors`, same `Accept`, out-of-enum `vendor` | **422** `VALIDATION_FAILED` — negotiation not reached |
  | `DELETE /connectors/{bogus}` | **404** |
  | `DELETE …/{bogus}/enablement` | **404** |
  | `PUT …/{bogus}/enablement` (valid body) | **404** |
  | `PUT …/{bogus}/sync-settings` (valid body) | **404** |
  | `POST …/{bogus}/sync/runs` | **404** |
  | `POST /activation-profiles/BOGUSCODE/deploy-to-uem` (valid body) | **404** `ACTIVATION_PROFILE_NOT_FOUND` |
  | `DELETE …/{bogus}/sync/runs/current` | **204** — see below |

  Every one of those eleven carried `Accept: application/pdf` and **not one
  answered 406**, including the four `GET`s whose spec keeps the declaration. So
  the full order is **`Content-Type` (415) → body validation (422) → resource
  resolution (404) → business rules (422 `VENDOR_MISMATCH`) → response
  serialization (406)**, and the flat "406 is enforced" recorded at v2005 is
  superseded: it holds only for a request that gets all the way to writing a
  body. Two consequences. A caller cannot use a restrictive `Accept` to probe
  anything — it is the one check that never short-circuits. And the seven
  operations v2018 stripped genuinely cannot return 406, so upstream's narrowing
  is right rather than an under-declaration.

  **`DELETE /connectors/{configId}/sync/runs/current` answers 204 on a connector
  that does not exist**, both with and without an `Accept` header, and the spec
  declares no `404` for it — consistent, but it means cancel-current-sync is an
  unconditional success that resolves nothing, so a caller cannot distinguish
  "cancelled a running sync" from "typo'd the configId". It is the only
  uem-connect operation with no `404` in its response map. Worth reporting
  upstream as a surface question rather than a defect.

  **The XML disagreement stands.** v2018 left the `NotAcceptable` prose unchanged,
  and `Accept: application/xml` on `GET /connectors` still answers **200** with
  `<ConnectorListResult>…`, re-probed 2026-09-02. The spec still says these
  operations produce only `application/json`. Still worth reporting upstream, and
  still not an SDK exposure except through `WithHeaders`, which does not reserve
  `Accept`.

  `TestAcceptance_SecurityCloudUemConnectAcceptNegotiation` pins all three facts
  and needs no fixture: 406 on the collection `GET` (which always resolves), 404
  — asserted as **not** 406 — on `DisableUemConnectorV1` with a bogus id, and the
  XML case as a limitation whose assertion fails the day upstream restricts the
  converter. It builds its own client via `jscClientWithHeaders`, because
  `WithHeaders` applies to every request and a restrictive `Accept` on the shared
  singleton would break every other test.

### PUT response shapes

`PUT /v1/…/groups/{id}` answers **200 with the updated `Group`**, not 204 — and it
is the only Security Cloud PUT that disagrees with its spec. `PUT dns/search-domains`,
`PUT dns/custom-hostname-mappings`, `PUT uem-connect/…/enablement` and
`PUT uem-connect/…/sync-settings` were each probed by idempotent round-trip (GET
current state, PUT it back unchanged, confirm nothing moved) and all four genuinely
return 204.

**A create's response shape is only ever knowable by probing it.** `POST /ztna/apps`,
`/ztna/grouped-gateways` and `/ztna/gateways` returned the full resource object for
months, then reverted to the spec-declared `CreateResponse` on or before v1439.
Nothing in the spec ever described the old behaviour, so no ingest could have
predicted either direction; an acceptance assertion on response *shape* caught it.

### Device groups v1 deprecation headers

Wire-verified header-by-header across all five v1 group operations:

| op | `Deprecation` header | spec `deprecated` |
|---|---|---|
| `GET /v1/groups` | `@1786492800` (2026-08-12) | **true** |
| `PUT /v1/groups/{id}` | `@1787616000` (2026-08-25) | absent at the time |
| `POST /v1/groups`, `GET`/`DELETE /v1/groups/{id}` | none | absent |

Two things follow. A wire-only deprecation is still surfaced, because
`logDeprecation` logs any runtime `Deprecation` header once per method+path —
nothing needed building for it. And **the successor the header names does not
exist**: `/v2/customers/{tenantId}/groups` is a third URL shape and answers 403,
as does every `/v2/groups/{id}` form. The server is telling callers to migrate a
write to a path that is neither published nor routed.

`ListDeviceGroupsV1` returns a **bare JSON array** and `ListDeviceGroupsV2` wraps it
in `{groups: []}`, so `ResolveDeviceGroupV1ByName` and `…V2ByName` differ in exactly
the way most likely to rot silently — v2 is the SDK's only `resultsField` user, and
the v1 bare-array sibling is what it is contrasted against. Both resolvers and both
Applies exist side by side, sharing the v1 create/update/delete ops since v2 is
list-only. **v1942 withdrew `GET /v1/groups` and `PUT /v1/groups/{groupId}`, which
would have collapsed all of that; the spec was held at v1897 instead — until
2026-09-04, when the v2 update handler was fixed and the withdrawal was taken.
As of then `ListDeviceGroupsV1`, `ResolveDeviceGroupV1ByName` and
`ApplyDeviceGroupV1` no longer exist, so the bare-array contrast above is
history: v2's envelope is the package's only device-group list shape.**

`Default Group` comes back with **no `id`** on both v1 and v2 — the reason
`GroupListItem` requires only `name`, and the reason `ResolveDeviceGroupV1ByName`
yields an empty ID for it.

### Security Cloud Enrollment (activation profiles), 2026-09-01

Ingested at **v1993**, which published `external/securitycloud-enrollment` for the
first time — in all three environments at once, having existed in none of them at
v1988. Six operations, tenant-scoped. Everything below was probed on the EU
gateway against a JSC-granted credential, with `GET /securitycloud/v1/categories`
→ 200 as the routed control and `GET /securitycloud/v1/nonsense-probe-xyz` → 403
`BAD_PERMISSIONS` as the unrouted control, both in the same invocation. A Jamf Pro
credential is useless here: it answers 403 on every `/securitycloud/*` path
including a deliberately nonsense one, so it cannot even classify routing.

**This section supersedes the earlier "not covered — no published spec" note, and
corrects it.** That note recorded `POST /v1/activation-profiles/delete-multiple`
as answering "204 and deleting nothing", concluding a created profile leaks an
undeletable enrollment code. The delete *does* take effect; what it does not do is
show up on the read surface. See the soft-delete row below.

| operation | status | what the wire does |
|---|---|---|
| `GET /v1/activation-profiles` | 200 | `{activationProfiles: [{code}]}`, no pagination params, no envelope counters. `origin` is a **required** query param |
| `POST /v1/activation-profiles` | 201 | body is `{"code": "…"}`, **not** the declared `{id, href}`; no `Location` header |
| `GET /v1/activation-profiles/{code}` | 200 | `{code}` and nothing else. 404 `NOT_FOUND` ("No such item exists.") for an unknown code |
| `POST /v1/activation-profiles/{code}/pause` | 204 | idempotent — a second pause is another 204, not a conflict. 404 for an unknown code |
| `POST /v1/activation-profiles/{code}/resume` | 204 | same |
| `POST /v1/activation-profiles/delete-multiple` | 204 | no body, no per-code result; 204 for an unknown code, an already-deleted code and a duplicated code alike |

#### The create response is not what the spec declares

`{"code": "…"}` where the spec declares `ActivationProfileResponse` `{id, href}`
plus a `Location` header. Verified **both with and without**
`Accept-Encoding: gzip` — identical body, no `Location` either way — so this is
*not* the href-injection plugin nulling a compressed body, which is what happens
on the DNS and ZTNA creates ([`href` is nulled by response
compression](#href-is-nulled-by-response-compression)). The field is simply never
sent.

`CreateActivationProfileV1` therefore carries a `responseType: "ActivationProfile"`
override. Without it the generated method decodes `{code}` into an
`ActivationProfileResponse`, yielding a zero-valued struct and **reporting
success** — the same silent-data-loss shape the v1439 ZTNA create revert had, in
the opposite direction.

#### Deletion is a soft delete the read surface does not reflect

The finding worth reporting upstream. After `delete-multiple` succeeds:

- `GET /v1/activation-profiles/{code}` still answers **200** with the code.
- The collection still returns the code, with no field distinguishing it from a
  live profile.
- Only a **write** reveals the state: pause or resume answers
  `409 STATE_CONFLICT` — `Activation profile with code: <code> is already
  deleted.` — in the service's own envelope, not `ApiError`.

Verified on seven profiles created and deleted during the probe, all seven
answering the 409 afterwards while all seven remained listed, and a pre-existing
profile answering 204/204 to pause/resume in the same session as the live control.
A 5-second settle and a repeated single-code delete changed nothing, so this is
not eventual consistency.

Two consequences. A caller cannot confirm a deletion: 204 covers "deleted",
"never existed" and "silently skipped" indistinguishably, and the read surface
will not settle it. And **every acceptance run leaves a permanent row in the
tenant's list**, which is why the suite creates exactly one profile per run and
folds every assertion that could have justified a second create into that one
request body.

#### Three declared constraints the server does not enforce

| declared | actual |
|---|---|
| `additionalProperties: false` on the create request | an undeclared key is accepted, 201 |
| `capabilities.note` `maxLength: 255` | 256 characters accepted, 201 |
| `platforms` `maxItems: 2` | `["iOS","MAC","iOS"]` accepted, 201 — the bound is applied *after* de-duplication; a genuinely three-valued list is refused |

The `note` and `platforms` cases are asserted in
`TestAcceptance_SecurityCloudActivationProfileLifecycle`'s single create, so they
fail the day upstream enforces its own schema. The `additionalProperties` case is
not expressible through a generated struct and lives only in the
`PublicApiCreateActivationProfileRequest` godoc.

#### One constraint the schema does not declare at all

`networkSecurity` and `vulnerabilityManagement` are **coupled**: both enabled or
both disabled, or the create is refused with `400 INVALID_FIELD` on
`capabilities` — `networkSecurity and vulnerabilityManagement must both be enabled
or both disabled`. `dataPolicy` alone is fine. Nothing in `PublicApiCapabilities`
says so.

#### What is enforced, and how it is attributed

All as `400 INVALID_FIELD` in the declared `ApiError` shape:

| field | trigger | description |
|---|---|---|
| `origin` | absent key | `Missing required attribute origin.` |
| `origin` | present but empty, **or** present and out of enum | `Origin not provided.` |
| `name` | absent or empty | `must not be blank` |
| `name` | 101 characters | `size must be between 0 and 100` |
| `platforms` | `[]` | `must not be empty` **and** `size must be between 1 and 2` (two details for one cause) |
| `platforms[]` | `["ANDROID"]` | `Only 'iOS' or 'MAC' platforms are accepted` — attributed to `platforms[]`, brackets included |
| `codes` | `[]`, absent, or 101 entries | `size must be between 1 and 100` |

Two notes on `origin`. The out-of-enum case reporting `Origin not provided.` when
it *was* provided misstates the cause and is worth reporting. And the absent-key
form is **unreachable through the SDK**: `Origin` is a required non-pointer
string, so an empty one marshals as `"origin": ""` and gets the present-but-empty
message; the absent-key message was only observable by hand.

`groupId` is **not validated for existence** — a nonexistent group ID is accepted
and answers 201, so a typo produces a profile silently scoped to nothing.

#### Two 400s arrive in the wrong envelope

Neither is the `ApiError` shape the spec declares for the status, so the SDK
parses no structured details out of either and only the raw body is matchable:

- **`capabilities: {}`** (the `minProperties: 1` violation) →
  `{"error": "INVALID_INPUT", "message": "Cannot create activation profile with
  given parameters for customer <tenant-uuid>", "logref": …, "statusCode": 400}`.
  So the requirement is real but enforced as a business rule, after field
  validation.
- **`origin` omitted from the list query** →
  `{"error": "BAD_REQUEST", "message": "Required parameter 'origin' is not
  present.", …}`. Reachable through the SDK, because the generated method drops an
  empty query param from the URL rather than sending `origin=`.

#### The list operation's documented error is wrong on both counts

The spec documents an invalid `origin` as `code: INVALID_PARAMETER`,
`field: origin`, `Only 'PUBLIC_API' value is accepted as origin.` The server sends
`code: INVALID_FIELD`, **no field at all**, `Unknown origin value.` Pinned in
`TestAcceptance_SecurityCloudActivationProfileRejections/list/origin_out_of_enum`
so whichever side moves, it shows.

#### The read model carries nothing

`ActivationProfile` is `{code}`. No name, capabilities, platforms or state — so
nothing a create sends can be read back, `pause`/`resume` have no observable
effect on any GET, and a name→ID resolver is impossible (there is no name in the
list). `PauseActivationProfileV1` and `ResumeActivationProfileV1` are therefore
covered as calls, not as outcomes.

---

### v2362's `deviceUnmanagedThreshold: 30` is ahead of the server (2026-09-30)

**Resolved 2026-10-08.** CI's acceptance run answered `404 NOT_FOUND` for `30` on
the bogus `configId`, with `14` as the control in the same invocation — validation
now passes it. The pin test was deleted; `…SyncSettingsValidation` carries the
enum. The table below is the 2026-09-30 record.

JSC environment credential, `GET /securitycloud/uem-connect/v1/connectors` at
200 and a bogus uem-connect path at `403 BAD_PERMISSIONS` as controls in the
same invocation. `PUT …/connectors/00000000-0000-0000-0000-000000000000/sync-settings`
with `{"vendor":"INTUNE","autoDeviceDeletion":"DISABLED","deviceFieldMappings":{},"deviceUnmanagedThreshold":N}`:

| N | answer |
|---|---|
| 14 | `404 NOT_FOUND` "Config with ID '…' doesn't exist" — validation passed |
| 30 | `422 VALIDATION_FAILED` "Invalid deviceUnmanagedThreshold: 30. Allowed values: 0, 1, 3, 5, 7, 14" (×2) |
| 31 | the same 422 naming 31 (×2) |

So the spec's new value is not accepted yet, and the server's own message still
lists the v1958 set. `deviceFieldMappings` must be an object: `[]` is
`422 "The request body could not be read"`, which masks every field check.

## Jamf Account (`account`) — organization scope

### The distributor fault changed shape: `400` became `500` (2026-10-08)

CI acceptance run, organization credential: `GET /partners/v1/distributor/configuration`
and `POST /partners/v1/distributor/validate-purchase-order` both answer
`500 [UPSTREAM_ERROR] The request could not be completed` — no Skyway attribution,
status raised from 400. The surface is still dead, so `isSkywayScopeFault` now also
matches a 500 carrying `UPSTREAM_ERROR`. The quote and purchase-order reads were
not reached (the tests stop at the first probe) and are unverified in this form.
This is the same body the deal-registration `500` carries.

### Both holds lifted: the server dropped `License.type` and renamed `authZeroRegion` to `region` (2026-09-14)

The two v1865 account holds came off together, five days after the v2100 re-probe
below confirmed both. This is the **same tenant** as that probe — `<org-a>`, US
gateway, organization scope so no scope header — with
`GET /licensing/v1/licenses` → 200 as the control in the same invocation and
`GET /licensing/v1/zzz-no-such-path` → `403 BAD_PERMISSIONS` as the unrouted
control.

**Establish the tenant identity before reading either result**, because tenant
variance is otherwise the obvious explanation and it is the wrong one here. The
five domains, the connection identifiers, the organization identifiers and the
region *values* are all the ones 2026-09-09 recorded:

| domain | connection | org | region |
|---|---|---|---|
| `<domain-1>` | `<con-1>` | `<org-a>` | `US` |
| `<domain-2>` | `<con-2>` | `<org-a>` | `US` |
| `<domain-3>` | `<con-3>` | `<org-c>` | `JP` |
| `<domain-4>` | `<con-4>` | `<org-d>` | `RAMP` |
| `<domain-5>` | `<con-5>` | `<org-a>` | `US` |

Domain, connection and organization identifiers are placeholders throughout, the
same placeholder for the same real value in every passage; the real ones are in
the untracked `docs/local/internal-provenance.local.md`.

Only the **key** moved:

```json
{"assignedConnection":"<con-1>","assignedConnectionOrgId":"<org-a>","region":"US"}
```

against 2026-09-09's `"authZeroRegion":"US"` for the identical connection. So
`region` on **5/5**, `authZeroRegion` on **0/5**, `authRegion` on **0/5**.
(`RAMP` is still on the wire, so the `enumAdditions` entry carrying it stays.)

**The spec renamed the same property to `authRegion`, so the spec is wrong too,
and that is what made the hold pointless rather than protective.** Holding at
v1865 leaves `AuthZeroRegion` permanently empty; ingesting v2176 leaves
`AuthRegion` permanently empty. The spec is its own evidence that `authRegion` is
an authoring slip: `Connection`, `ConnectionSummary` and `BaseConnectionSettings`
all name the identical `Region` component `region`, the wire agrees with those
three, and `DomainAllocationConnection` is the only schema in the file that does
not. `propertyRenames` corrects it, which panics the day the spec declares
`region` — the notification to delete the entry. Report the slip upstream.

**Licensing: `type` is off the DTO, not merely unpopulated.** 19 rows, the key
absent on **all 19**, deterministic 2/2 — against 2026-09-09's 16 rows with
`type` non-null on **16/16**. The distinguishing control is that this service
**serializes nulls**: `addOnType`, `bundleProductCode` and `contactId` all come
back as explicit `null` in the same row, so an absent key is a schema change and
not an empty column.

```json
{"activationCode":"…","addOnType":null,"assetId":"…","bundleProductCode":null,
 "contactId":null,"endDate":"2030-02-28T06:00:00.000Z","licenseType":"BETA",
 "productName":"Jamf Pro for iOS","productParent":"PRO","productTopLine":"PRO",
 "purchasedSeats":10,"renewalDate":"2030-02-28T06:00:00.000Z","sku":"PRO-COM-IOS",
 "startDate":"2025-02-28T06:00:00.000Z","title":"Jamf Pro for iOS"}
```

`licenseType` is non-null on 11 of the 19 and unaffected. `GET /v1/licenses` is
the licensing spec's **only** operation, so that one body is the entire surface
the hold was protecting — there is nowhere else `type` could still appear.

**Corroborated on `<org-b>` the same day, which is the check that actually
settles it.** The reading above is one tenant, and one tenant cannot tell a
schema change from a staggered rollout however good its null control — so
`<org-b>`, the second tenant of the 2026-09-04 pass below, was re-probed:
**24 rows, the `type` key absent on all 24**, deterministic 2/2, HTTP 200 with
`GET /licensing/v1/zzz-no-such-path` → `403` as the unrouted control in the same
invocation. It is identifiably that tenant and not a third: 24 licences with
`licenseType` non-null on 16 of them, matching its row in the table below.

That matters more than a fresh tenant would, because it is a **before and after
on the tenant that had the field**: the same 24-row list carried `type` populated
on every row on 2026-09-04 and carries it on none now. The null control holds
there too, and harder — row 0 comes back with six explicit nulls
(`activationCode`, `addOnType`, `bundleProductCode`, `contactId`, `endDate`,
`renewalDate`) against a 15-key row shape with no `type` anywhere. So both
tenants that populated the property have stopped, the spec's deletion is the
server's behaviour rather than an environment ahead of it, and the removal is
safe to take.

**The general lesson is about what an absent key proves.** A null-skipping
serializer makes absence and emptiness indistinguishable, and a small sample
makes both indistinguishable from variance. Here the same response carried
explicit nulls, which is what made one tenant *defensible*; it took the second
to make it **settled**. The rule this yields: a null-serialization control
licenses the claim "the property is off the DTO on this tenant", and nothing
more. Generalising from that to "the property is gone" needs a second tenant,
and the cheapest second tenant is the one an earlier pass already used — it
turns a single reading into a before-and-after.

### v2204's two new deal-registration operations are routed, authorized and broken (2026-09-18)

GitOps v2204 took `account-partners` from `info.version` 1.0.0 to 1.1.0 and
added exactly two operations —
`POST /v1/deal-registrations` and
`GET /v1/deal-registrations/{partnerRegistrationId}` — with the two schemas
behind them and no change to anything already there. Both are whitelisted per
the house rule, bringing the `account` package to 20 methods. Both answer a
deterministic 500.

`<org-a>`, US gateway, organization scope so no scope header, with three
controls in the same invocation:

| operation | status | body |
|---|---|---|
| `GET /partners/v1/deal-registrations` | 200 | `{"totalCount":0,"results":[]}` (control) |
| `GET /licensing/v1/licenses` | 200 | 19 licences (credential control) |
| `GET /partners/v1/no-such-surface` | 403 | `BAD_PERMISSIONS` (unrouted control) |
| `GET /partners/v1/deal-registrations/00000000-0000-4000-8000-000000000000` | **500** | `{"httpStatus":500,"traceId":"7ef60bb975d7c2195209eb38c5e72645","errors":[{"code":"UPSTREAM_ERROR","field":null,"description":"The request could not be completed"}]}` |
| `GET /partners/v1/deal-registrations/not-a-uuid` | **500** | identical body |
| `POST /partners/v1/deal-registrations` `{}` | **500** | identical body |
| `POST /partners/v1/deal-registrations` (full plausible body) | **500** | identical body |

**Routed and authorized, not unrouted.** The unrouted tell in this namespace is
the repeated `403 BAD_PERMISSIONS` the bogus-path control returns, and neither
new operation gives it. The platform error envelope with a `traceId` puts the
fault behind the gateway.

**Deterministic, 3/3 each.** Re-run at 2026-09-18 by curl and again through the
SDK's own generated methods, which agreed — worth stating, since SDK-mediated
observation has disagreed with curl before (Go's unasked `Accept-Encoding:
gzip` nulling `href` on the Security Cloud creates).

**The create never reaches field validation, so nothing was created.** An empty
body and a fully-populated one produce the identical 500, which rules out a
validation verdict. That also means the doomed-request trick cannot probe any
`DealRegistrationCreate` constraint while the fault stands — the same position
the distributor writes are in, for a different reason.

**It is a different upstream from the distributor fault, and the distinction is
load-bearing.** The five distributor operations answer `400` with the fault
*attributed* in the description ("… via Skyway distributor service"); these two
answer `500` with the generic "The request could not be completed" and no
attribution. So `isUnattributedUpstreamFault` in the acceptance suite is a
separate matcher from `isSkywayScopeFault`, both keyed on code and status
together rather than status alone — otherwise a fix to either upstream would
read as a fix to both, and a genuine 500 from a third cause would be swallowed.

**The claim one credential cannot settle.** Whether this is a service fault or
the answer to an organization that is not a registered reseller partner.
`<org-a>` is a UAT sandbox organization; its deal-registration collection is
empty, which is equally consistent with "no registrations" and "not a partner".
Settling it needs a credential for a real partner organization. **Report
upstream either way**: a 500 is the wrong answer to "you are not a partner", and
the spec declares 401/403/404/500 with no unregistered-partner case.

**Two spec observations from the same pass.** `DealRegistrationCreate` declares
**no `required` set at all**, so all 20 of its fields generate as pointers and
neither the SDK nor (while it 500s) the server will tell a caller what a valid
submission needs. And the create's declared `href` example is
`https://account.jamf.com/api-external/v1/partners/deal-registrations/{id}` —
not the gateway, so not callable by this SDK, the same shape already recorded
for the App Installers create. `DealRegistrationCreated.ID` is the field to use.

**Update 2026-12-09: the item read is fixed.** `GET /partners/v1/deal-registrations/00000000-0000-4000-8000-000000000000`
answers `404 NOT_FOUND` "Unable to find deal registration with id …" (3/3, curl and
SDK; the list control answers `200 {"totalCount":0,"results":[]}`), which is what the
spec declares. The create still answers the 500. The empty collection leaves no
identifier for a real round-trip.

Pinned by `TestAcceptance_AccountDealRegistrationItemAndCreate`, which
**asserts** the create's 500 (and, until 2026-12-09, the item's) rather than calling `skipOnServerError`: that helper is
right for a transient 5xx and precisely wrong for a permanent one, since a
skipping test can never report the fix. Each branch names its replacement
coverage, and the test fails loudly if the create ever *succeeds* — a deal
registration has no delete on any published surface, so a run that submits one
has left a permanent record with Jamf.

### Re-probed at v2100: both holds stand, and `partners` turns out to be granted (2026-09-09)

v2100 changed neither held spec, so the hold question is unchanged; the probe
was run anyway because the holds are the only reason the SDK is behind on any
spec. Tenant A (`<org-a>`, US gateway, organization scope so no scope
header), with `GET /licensing/v1/licenses` → 200 as the control in the same
invocation and `GET /licensing/v1/nope-not-a-path` →
`403 BAD_PERMISSIONS` as the unrouted control:

- **Licensing.** `type` non-null on **16/16** rows, `licenseType` on **8**.
  Both fields present in the key union, so `authRegion`-style rename is still
  ruled out and taking v2082 would still drop a populated classifier.
- **SSO.** All five domains resolved through
  `GET /sso/v1/domains/allocation/{domain}` → 200, and every connection
  carries `authZeroRegion` and no `authRegion`:
  `{"assignedConnection":"<con-1>","assignedConnectionOrgId":"<org-a>","authZeroRegion":"US"}`
  — **5/5**, values `US`×3, `JP`, `RAMP`. (`RAMP` is the undeclared region the
  SDK carries via `enumAdditions`; it is still on the wire.)

**The recorded claim that `account-partners` "403s on both organization
credentials" is wrong, and the mistake is the same shape as the
`/sso/v1/domain-allocations` one: a namespace judged from one path.**
`GET /partners/v1/deal-registrations` answers **200**
(`{"totalCount":0,"results":[]}`). What 403s is nothing — all five distributor
operations are routed *and* authorized, and every one answers the standing distributor-service fault:

| operation | status | body |
|---|---|---|
| `GET /partners/v1/deal-registrations` | 200 | `{"totalCount":0,"results":[]}` |
| `GET /partners/v1/distributor/configuration` | 400 | `[UPSTREAM_ERROR] Failed to get configuration via Skyway distributor service` |
| `GET /partners/v1/distributor/quotes/NOPE123` | 400 | `… Failed to get quote NOPE123 via Skyway distributor service` |
| `GET /partners/v1/distributor/purchase-orders/NOPE123` | 400 | `… Failed to get purchase order NOPE123 via Skyway distributor service` |
| `POST /partners/v1/distributor/validate-purchase-order` `{}` | 400 | `… Failed to validate purchase order via Skyway distributor service` |
| `GET /partners/v1/nope-bogus` | 403 | `BAD_PERMISSIONS` (unrouted control) |

Note the last write: `{}` does not reach body validation — the upstream call
fails first — so **field validation on this operation is upstream-side**, and
the doomed-request trick cannot probe it while that fault stands.

The whole account lane is consequently green for the first time: every
`TestAcceptance_Account*` test passes or skips on a write opt-in
(`JAMFPLATFORM_ACC_ORGANIZATION_WRITE_OK`, plus the SSO-create skip that names
the 500 `UPSTREAM_ERROR`), and **none skips for want of a credential**. The two
`isSkywayScopeFault` pins fired as designed, asserting the block rather than
tolerating it. Read that green carefully, though: as of v2204 **three** of the
lane's tests pin an upstream fault rather than exercising a working surface —
the two distributor pins and the deal-registration one added above — so green
means "the recorded faults are still the recorded faults", not coverage.

### Both holds re-confirmed on two organization tenants (2026-09-04)

The `account-licensing` and `account-sso` holds have stood since v1865. v2082
changed each spec by exactly the one field its hold names — plus a `servers`
region-enum narrowing `[us, eu, apac]` → `[us]`, which the SDK never reads —
so the whole question is whether the wire has caught up. It has not, on either.

Two **independent organization tenants**, both on `https://us.api.jamfcloud.com`,
organization scope so no scope header, each with
`GET /licensing/v9/bogus` → `404 page not found` as the unrouted control:

| | tenant A `<org-a>` | tenant B `<org-b>` |
|---|---|---|
| licences | 16 | 24 |
| SSO domains | 5 | 7 |
| SSO connections | 5 | 6 |

**Licensing: `License.type` is populated 40/40 and is not redundant.**
v2082 deletes the property (it was `deprecated: true`, `type: string`,
`example: JAMF_PRO_SUBSCRIPTION`). On the wire it is present and non-null on
every row of both tenants.

It is **not** a rename of `licenseType`: both fields coexist, and `licenseType`
is non-null on only 8/16 and 16/24. It is **not derivable** either — on **17 of
the 40** rows `type` equals none of `licenseType`, `addOnType` or
`productTopLine`:

```
productName                     type                      licenseType     addOnType
Jamf Trust                      JAMF_SECURITY_CLOUD       null            JAMF_TRUST     <- disagrees with addOnType
Jamf Data Policy                JAMF_SECURITY_CLOUD       NFR             null
Jamf Threat Defense             JAMF_PROTECT              NFR             null
Jamf Private Access             JAMF_PRIVATE_ACCESS       NFR             null
Jamf Pro for iOS                JAMF_PRO_SUBSCRIPTION     SUBSCRIPTION    null
Jamf Pro for macOS              JAMF_CLOUD_SANDBOX        SANDBOX_DEV     null
Jamf Connect                    JAMF_CONNECT              NFR             null
```

`type` is a product-family classifier; `licenseType` is a commercial class
(`NFR`, `BETA`, `SUBSCRIPTION`, `SANDBOX_DEV`) and `addOnType` only ever covers
add-ons. Two rows both read `JAMF_SECURITY_CLOUD` under different
`productName`/`addOnType` combinations, which no other field expresses. So the
removal is a **silent loss of information on 42% of rows**, not a tidy-up of a
duplicate — a stronger claim than the "populated 16/16" this hold was first
recorded with, and the one to put upstream.

**SSO: the wire sends `authZeroRegion` on 11/11 connections and `authRegion` on
none.** v2082 renames the property (and drops "Auth0" from two descriptions).
Every connection on both tenants carries exactly
`["assignedConnection", "assignedConnectionOrgId", "authZeroRegion"]`:

```
GET https://us.api.jamfcloud.com/sso/v1/domains/allocation/reddawgramp.com  → 200
{"domain":"reddawgramp.com","connections":[{"assignedConnection":"con_...",
 "assignedConnectionOrgId":"org_...","authZeroRegion":"RAMP"}],"jamfIdEnabled":true}
```

Tenant B exercises all five region values across its seven domains — `US`, `EU`,
`AU`, `JP` and `RAMP` — which independently confirms the `RAMP` `enumAdditions`
entry is still load-bearing: v2082 still declares `Region` as
`[US, EU, AU, JP]`.

**A recorded diagnosis was wrong, and the error is the reusable part.** This
hold was previously marked un-re-probeable: "`/sso/v1/domain-allocations`
answers `403 BAD_PERMISSIONS` for that credential while `/sso/v1/connections`
answers 200 in the same session, so the capability is ungranted rather than the
endpoint being absent; it needs a credential holding `sso-domains`."

**There is no `/sso/v1/domain-allocations` path.** The operation is
`GET /v1/domains/allocation/{domain}`, and it answers **200** on both
credentials with no special grant. The 403 came from probing a path the spec
never declared, and in this namespace the gateway's refusal of an unmapped path
is byte-identical to its refusal of an ungranted one — same `403`, same
`BAD_PERMISSIONS`, same body. So a wrong URL manufactured a capability gap and
parked a re-probe for a month.

**Read the path out of the spec before concluding a capability is missing**, and
prefer a *declared* sibling in the same namespace as the control: here
`GET /sso/v1/domains` → 200 would have shown the credential reaches SSO domains
perfectly well. (a domain on tenant B returns `connections: []` with
`jamfIdEnabled: true`, so the read is also safe on a domain with no
allocations — no fixture needed to exercise it.)

**`account-partners` is still ungranted.** `GET /partners/v1/partners` → `403
BAD_PERMISSIONS` on **both** organization credentials. Constant across two
credentials, which by the usual rule points at a missing authorization rule
rather than a per-credential grant — but partners is a Jamf-internal surface, so
an unentitled-by-design 403 is equally consistent. Its acceptance coverage
remains unexercised either way.

### Probed 2026-09-02: `RAMP` is accepted on write, and the connection body has a testable tell

One organization (`<org-c>`), controls in the same
invocation throughout. Three findings and one correction to this document.

**`RAMP` is in the server's *write* vocabulary too, not merely its read one.**
`POST /sso/v1/connections` answers `400 BAD_REQUEST "Unsupported region: ZZZZ"`
for a value outside the set, and `region: "RAMP"` does **not** get that answer —
it passes the region check and reaches the upstream call, byte-identically to
`US` and `EU` in the same run (all three `500 [UPSTREAM_ERROR]`, the bogus
`.invalid` domain being what stops them). So the omission is not a read-only
vocabulary the spec deliberately excludes from writes; it is simply missing.
Verified no connection was created: the collection stayed at 22 rows across all
five probes.

**The earlier "not patchable locally" verdict was wrong, and is worth recording
because it was reached for a good reason.** `schemaPatches` does address
properties by dotted path and `Region` is a bare top-level enum, so that key
genuinely cannot reach it — but the conclusion drawn from that ("fix belongs
upstream") treated the existing config keys as the limit of what was possible.
The generator gained `enumAdditions` instead: schema name → values to append,
panicking when the value is already declared so the entry expires the day
upstream publishes it. `RegionValues()` now returns five values and
`TestAcceptance_AccountSsoRegionEnumCoversTheWire` pins the enum against a live
organization's connections, so a sixth region fails a wire test rather than a
consumer's `terraform plan`. Still report it upstream.

**`connection: null` and `connection: {}` are distinguishable from a populated
settings object**, which is what makes the request body assertable without
creating anything:

| body | answer |
|---|---|
| `"connection": null` | `400 BAD_REQUEST "A connection requires a region"` |
| `"connection": {}` | `400 BAD_REQUEST "A connection requires a region"` |
| `"connection": {…, "region": "MARS"}` | `400 BAD_REQUEST "Unsupported region: MARS"` |
| `"connectionType": "NOPE"` | `400 MALFORMED_REQUEST_BODY` (Jackson subtype registry, ahead of everything) |

`TestAcceptance_AccountSsoConnectionBodyReachesTheServer` uses exactly that: an
OIDC variant carrying `region: "MARS"`, asserting the region check quotes the
value. A *"requires a region"* there means the union marshalled to null or an
empty object, so the test fails for the one reason it exists to catch. It is safe
by construction rather than by cleanup — region validation runs ahead of the
upstream call, so the request cannot create a connection.

That matters because until 2026-09-02 `ConnectionRequest.Connection` was `any`:
a discriminator-less `oneOf` reached through a property, which the generator had
no branch for. Nothing type-checked the create or update body, the four settings
schemas were emitted as Go types no signature referenced, and **no test in the
module had ever serialised one** — the generated stub calls `CreateConnection`
with a bare `&ConnectionRequest{}` and puts nothing on the wire. See
[STYLE.md](STYLE.md#schema-handling) for the fix and for the `any`-field guard
that now fails generation on the class.

**All 18 account privileges are corroborated three ways**, which is what
justified supplying them locally after the earlier decision not to:
the account specs' own source `config.yaml`
`requiredPrivileges`; the hand-written OPA rules in
the gateway's authorization policy for the `account` namespace; and
`TestScopedPrivilegesUseGAVocabulary`, which validated every identifier against
the published capability reference with no addition to `gaCapabilityActions`.
The `config.yaml` for each spec states the cause in its own closing comment:
these routes resolve the organization from the token, Tyk's
`request-context-allowed-sources` is `[token]`, so the beta scope-prefix
transform does not apply and **the build strips `x-required-privileges` from the
published artifact by construction**. Note the rego accepts *either* the GA
capability or a retired `read:org:*`/`update:org:*` permission
(`lib.has_any_of_permissions`); only the GA form is carried, because `Scoped` is
a conjunction.

**Unrelated read-back gap, re-confirmed on the wire.**
`GET /sso/v1/connections/{id}` returns no `enabledProducts` and no
`enabledEnvironments` (checked on the RAMP connection, which the collection
reports as enabled for `PRO`), and `ConnectionSummary.enabledApplications`
carries product *names* only, never tenant ids. So the part of a connection a
client writes cannot be read back, and drift detection for it is impossible.
Compounding it, no endpoint in this SDK lists an organization's tenants or
environments — `ListLicenses` is a commercial record with nothing joinable, and
`GetCsaTenantIdV1`/`GetM2MTenantIDV1` return the *caller's own* tenant and need
tenant or environment scope, which an organization-scoped integration does not
have. An organization-scoped tenant/environment listing is the missing
primitive. Report upstream.

### Re-probed 2026-09-01: three of the recorded faults have flipped, and two of them broke the SDK

Two organization credentials, two different organizations
(`<org-a>` and
`<org-c>`), a bogus-path 403 control in every run.
Read the older sections below as history, not as current behaviour.

| recorded fault | 2026-09-01 | consequence |
|---|---|---|
| `GET /sso/v1/connections` → 502 | **200** on both credentials | fixed upstream; the 502 branch is now a regression guard |
| list endpoints send a **bare array**, not `{totalCount, results}` | **all four send the envelope** the spec declares | **every account list method failed to decode.** Fixed: `responseType: "[]T"` → `unwrapResults: "[]T"`, which keeps the `([]T, error)` signature |
| `Domain.id`/`verifiedTldId` are **bare numbers** declared as strings | **quoted strings**, as declared | inert — `json.Number` accepts both forms, which is why it was the right target. Keep it |
| distributor `400 invalid_scope: skyway-use2-product` | `400 [UPSTREAM_ERROR] Failed to … via Skyway distributor service` | same surface still dead, new text; `isSkywayScopeFault` widened to match both |
| `Region` enum omits `RAMP` | **still true** | see below — now seen in *both* organizations |

**The envelope flip is the one that mattered, and nothing caught it.** Four
methods — `ListLicenses`, `ListDomains`, `ListConnections`,
`ListDealRegistrations` — returned
`json: cannot unmarshal object into Go value of type []account.License` and had
been doing so since the server changed. The generated httptest handlers assert
whatever shape config declares, so they passed throughout; only an acceptance run
against the wire could see it. **A `responseType` override that contradicts the
spec is a standing liability: it is right only until the server agrees with its
own spec, and nothing fails when that happens.** Prefer `unwrapResults`, which
follows the spec's envelope and still hands the caller a slice.

**That first fix was symmetric to the bug, and has since been replaced.**
Swapping `responseType: "[]T"` for `unwrapResults: "[]T"` moved the hardcoded
assumption from the array to the envelope; a flip back would have produced
`json: cannot unmarshal array into Go value of type struct{…}` on every call, the
identical outage in the other direction, with the identical absence of any test
signal. `unwrapResults` now generates a call to `client.UnwrapResults[T]`, which
decides the shape from the first non-space byte of the body and accepts both. The
six affected methods keep their `([]T, error)` signatures, so nothing downstream
changed — `terraform-provider-jamfplatform` calls `ListDeviceGroupMembers` from
five places and needed no edit.

No new silent path came with it: an envelope omitting the results key, `{}`, and
`null` already decoded to an empty slice under the struct decode, and the only
case that changed from error to empty is a bare `[]`, which means zero rows.

**The detector moved to the acceptance suite, which is the only layer that sees
the wire.** `assertListBodyShape` fetches a list endpoint outside the generated
methods and asserts the shape, so a future flip fails a wire test instead of a
consumer's `terraform plan`. Observed shapes:

| endpoint | shape | when |
|---|---|---|
| `GET /licensing/v1/licenses` | envelope | 2026-09-01, two organizations (array before) |
| `GET /partners/v1/deal-registrations` | envelope | 2026-09-01, two organizations (array before) |
| `GET /sso/v1/domains` | envelope | 2026-09-01, two organizations (array before) |
| `GET /sso/v1/connections` | envelope | 2026-09-01, two organizations (array before) |
| `GET /device-groups/v1/devices/{id}/device-groups` | envelope | **2026-09-02**, wire, `ListDevices` as the control in the same run |
| `GET /device-groups/v1/device-groups/{id}/members` | envelope | inferred, not probed — the struct decode it used until 2026-09-02 accepted nothing else, so every passing run of `TestAcceptance_DeviceGroup_ListMembers` is evidence. The assertion now dates it properly on the next run |

**Widening `isSkywayScopeFault` exposed a false pass.**
`TestAcceptance_AccountPurchaseOrderValidation` had been logging
"correctly rejected the bogus order (400)" for both distributor POSTs when the
400 was the Skyway fault, not a validation verdict — nothing had validated the
payload. It now fails, correctly.

**`RAMP` is a fifth `Region` the spec's enum omits**, and it is no longer a
single sighting: it appears on `ConnectionSummary.region` in **both**
organizations (1 of 5 and 1 of 22) and on `DomainAllocationConnection.authZeroRegion`
for an allocated domain on a non-production environment. `type Region = string`, so nothing mis-decodes,
but `RegionValues()` exists to feed `stringvalidator.OneOf` and would refuse a
region the server itself returns. **Now carried locally** through
`enumAdditions` — see the 2026-09-02 section below, which also records the
earlier "not patchable locally" verdict and why it was wrong.

**`POST /sso/v1/connections` cannot succeed.** Every well-formed body answers
`500 [UPSTREAM_ERROR] "The request could not be completed"` — probed across a
PENDING domain, a nonexistent domain, a VERIFIED domain, and a body omitting the
oneOf variant's own required members. Only the checks *ahead* of the upstream call
answer anything else, which also fixes the validation ordering: JSON parse
(`MALFORMED_REQUEST_BODY` for an unknown `connectionType` or `product` — Jackson's
subtype registry, the same tell as uem-connect) → top-level bean validation
(`FIELD_VALIDATION` on `connectionType`/`connection`/`domains`/`enabledProducts`)
→ `400 BAD_REQUEST "Unsupported region: MARS"` → upstream 500. **The oneOf
variant's fields are never validated.** So the spec's "every domain must already
be verified" is unobservable, and there is no create to test. Report upstream.

**Domains are the one complete CRUD surface, and delete is a hard delete.**
Full lifecycle wire-verified: `POST /sso/v1/domains` → **201** with a full
`Domain` body and no `Location` header; the row appears in the collection;
`GET /sso/v1/domains/allocation/{domain}` → 200 `{connections: [], jamfIdEnabled:
true}`; `DELETE` → **204**; then the allocation 404s, a second `DELETE` 404s (so
**delete is not idempotent**) and the collection is back to its prior count.
Unlike Security Cloud enrollment's soft delete, nothing is left behind. A
duplicate create is `409 CONFLICT "Domain is already added to your organization"`,
and **domain matching is case-insensitive** — `JAMFSDKPROBE-…CLICK` collided with
the lower-cased row, confirming the spec's "lower-cased on storage".
`.invalid` domains are accepted; `"not a domain"` is `400 BAD_REQUEST
"Invalid domain provided"`.

**Verification is rate-limited from `lastModifiedDate`, and `CreateDomain` sets
it — so create-then-verify can never reach a verification verdict.**
`POST /sso/v1/domains/{id}/actions/verify` answered
`400 BAD_REQUEST "Can only verify once every five minutes"` on a domain that had
never been verified, both immediately after the create and again 3m24s later.
`TestAcceptance_AccountDomainLifecycle` now reports that case separately instead
of logging it as a correct rejection. One unexplained observation alongside it:
`lastModifiedDate` and `verificationExpirationDate` advanced 37 seconds after the
create with only GETs in between, which pushes the rate-limit window out further;
cause not identified.

**The rest of the read surface is faithful.** `Connection` matched the wire
exactly across all five connections in one organization and all four
`connectionType` variants (`WAAD`, `OKTA`, `OIDC`, `GOOGLE_APPS`): zero wire-only
keys, zero spec-only keys, at top level and through every nested
`azureOptions`/`extOptions`/`googleOptions`/`oidcOptions`/`oktaOptions`/`sessionInfo`.
Item-level 404s are coherent too — `NOT_FOUND` for a bogus connection id, domain
id and allocation domain alike. `License.assetId` is **nullable** (8 null rows in
one organization), so it is not a dedupe key.

### The 2026-08-27 baseline

Wire-verified 2026-08-27 with a real organization credential, URLs exactly as
generated. **Note the `/api` prefix in this table is historical** — it now
answers `404 page not found`:

| endpoint | result |
|---|---|
| `GET /api/licensing/v1/licenses` | 200 — 16 real licence rows |
| `GET /api/sso/v1/domains` | 200 — 5 real domain rows |
| `GET /api/partners/v1/deal-registrations` | 200 `[]` |
| `GET /api/sso/v1/connections` | **502** `An upstream service returned an error` |

Three things only the wire could tell us:

- **US only.** The `account` tyk product ships *only* `use1` api-definitions in
  every environment — no euc1, no apne1. An EU credential cannot reach these and
  the failure will not look like a region problem. Use `https://us.api.jamfcloud.com`.
- **The list endpoints return bare JSON arrays, not the spec's
  `{totalCount, results}` envelope.** All four are declared as envelopes with both
  members `required`; the server sends `[…]`. Following the spec produced methods
  that fail every decode. Fixed with `"responseType": "[]License"` etc.
- **`Domain.id` and `Domain.verifiedTldId` are JSON numbers declared as strings.**
  The spec's own description is self-aware — *"Treat it as an opaque string, even
  though it is currently a decimal number"* — but it declares `type: string` and
  the server sends `1552`, unquoted. `json.Number` is the honest target: it
  decodes the number, preserves the text, and converts to the string the
  `domainId` path params want.

**A sweep that skips null values will miss these, and did.** The first pass
reported `Domain.id` as the only mismatch because it compared only non-null
values and `verifiedTldId` was null on all five sampled domains. A larger
organization populated it and the decode failed on row 31. **Treat "no
mismatches" from a small sample as unproven, not as clearance.** The reliable
predictor was in the spec: a `type: string` field whose `example` is a bare
decimal. Those two are the only such fields across the three account specs —
every other string-typed `*Id` carries a UUID, a Salesforce key, an `org_` handle
or a hex trace ID.

**The whole distributor surface is blocked by a half-finished Skyway scope
migration.** `GET /api/partners/v1/distributor/configuration` answers `400` with
an OAuth body on an API path: `{"error":"invalid_scope","error_description":
"Invalid scopes: skyway-use2-product"}`. The partners backend calls Skyway and in
**prod** asks for a scope that exists only in **dev**; prod declares
`skyway-use1-product` and, since a gateway API-definition change, a
region-independent `skyway-product` added for exactly this purpose. Nothing to fix
in the SDK — the URL is confirmed correct, every non-distributor endpoint on the
same credential returns 200, and the gateway's account policy carries the full
distributor surface, so authorization passes. **Note the tell: an `invalid_scope` OAuth error
arriving on a resource path means a *backend* service failed its own token
exchange, not that the caller's credential is wrong.** `isSkywayScopeFault`
matches on the scope name rather than the status code, because a 400 from these
endpoints could equally be a genuine validation verdict.

The 502 on `/sso/v1/connections` is an upstream fault, but note its body is the
account service's own envelope (`{classification, fields, message}`) — a fourth
dialect none of the shapes under [Error handling](#error-dialects) cover.
`Details()`/`FieldErrors()` parse nothing from it. It is also retryable, so a
client with the default policy sits on it until the context deadline.

**No `x-required-privileges` anywhere in these specs** — 0 privileged ops in every
variant, and no `-beta` variant to take them from. So `account/permissions.go` is a
registry of `Scoped: nil`. That is honest reporting, not a gap.

### Held back from v1872

Two breaking changes in the account specs are **ahead of the server** and were not
ingested. Probed 2026-08-29 with the US organization credential, control in the
same invocation:

| probe | result |
|---|---|
| `GET /sso/v1/domains/allocation/{domain}` × all 5 | 200 — **`authZeroRegion` on 5/5, `authRegion` on 0/5** |
| `GET /licensing/v1/licenses` | 200, 16 rows — **`type` populated on 16/16** |

**Re-probed 2026-09-01 across two organizations — both holds stand.**
`License.type` is non-null on **261/261** rows (16 + 245) with 14 distinct values;
`licenseType` is a separate field, non-null on only 8/16 and 711/735, so it is not
the successor. `authZeroRegion` is the wire name on **12/12** connection objects
across 17 domains in both organizations; `authRegion` appears nowhere. Keep
`account-licensing` and `account-sso` at v1865.

So `DomainAllocationConnection.authZeroRegion` → `authRegion` and the removal of
`License.type` would both be **silent** regressions: nothing sets
`DisallowUnknownFields`, so a renamed field the server does not send decodes to
nil and a removed field the server still populates simply becomes unreachable.
Neither fails a test.

**`License.type` is not recoverable by a single substitution when it does land.**
It mixes two taxonomies: on the 5 BETA/NFR rows it duplicates `licenseType`
exactly; on the other 11 it names a product while `licenseType` is `NFR` or null.
Nothing loses its only identification, but there is no one rule — the Jamf Trust
row is `type: JAMF_SECURITY_CLOUD` with `addOnType: JAMF_TRUST`,
`productTopLine: TRUST` and `productParent: SECURITY_CLOUD`, all four different.

**Report upstream: the `Region` enum is incomplete.** It declares `[US, EU, AU, JP]`
and the wire returned **`RAMP`**. Nothing breaks today because `Region` is a
`string` alias, but `RegionValues()` exists to feed `stringvalidator.OneOf` and
would refuse a region the server itself returns. Re-confirmed 2026-09-01 in a
*second* organization, and 2026-09-02 shown to be accepted on **write** as well —
carried locally through `enumAdditions` since then. The "cannot be patched
locally" verdict this note used to end on is superseded; see the 2026-09-02
probe at the top of this section.

---


### `/organization` is published and not mounted (2026-09-30)

v2362 published `external/account-organization` (Jamf Account Organization
API: environments and tenants). US gateway, organization credential, all
reads, repeated:

| request | answer |
|---|---|
| `GET /licensing/v1/licenses` (control) | 200, 19 rows |
| `GET /licensing/v1/bogus` | `403 BAD_PERMISSIONS` — mounted namespace |
| `GET /zzzbogusns/v1/environments` | `404 page not found` (plain text) |
| `GET /organization/v1/environments` | `404 page not found` (plain text), ×3 |
| `GET /organization/v1/tenants` | `404 page not found` (plain text), ×3 |
| `GET /organizations/…`, `GET /account/…` | `404 page not found` |

So the namespace is unrouted at the gateway — the answer a nonsense namespace
gets — not refused by a service. The EU gateway answers the same for
`/organization` and for `/licensing` alike, consistent with `account` being
US-only. No write was attempted: creating or deleting an environment is an
organization-level change. The spec declares no `x-required-privileges`,
`_permissions/routes.yaml` has no entry for it, and the published permissions
map (refreshed the same day) has no environment or tenant capability.

**Re-probed the same day after the credential was granted the new environment
CRUD permission, and nothing moved** — fresh token, `/licensing/v1/licenses` at
200 and `/licensing/v1/bogus` at `403 BAD_PERMISSIONS` as controls, both
`/organization` reads still `404 page not found` ×2, identical to
`/zzzbogusns/…`. Seven alternative mounts (`/account/organization`,
`/accounts`, `/org`, `/environments`, `/tenants`, `/organization/v2`, an
unversioned `/organization/environments`) answer the same, and all three
environments' `servers` agree on `/organization`. That is the expected result:
the plain-text 404 is the gateway's router, which runs before authorization,
so a grant cannot change it — the missing piece is an api-product listening on
`/organization`. The token is opaque, so the grant itself is not observable
from the client.

## AI Governance (`aigovernance`) — environment scope

### Every 2xx really does carry `Jamf-Preview: true`, and the SDK cannot show it to a caller (2026-09-14)

v2192's `info.description` asserts that "every successful (2xx) response
carries a `Jamf-Preview: true` header"; v2121 had already declared the header
on all twelve operations. It is true on the wire. Probed with an EU environment
credential — the same environment every ai-governance probe in this section
uses, identifiable by its 3 tools and 2 policies — with a bogus path in the
same namespace as the control in the same invocation:

```
$ curl -D - .../ai/governance/policies/v1/nonexistent-control
HTTP/2 403                          # unrouted control

$ curl -D - .../ai/governance/policies/v1/tools
HTTP/2 200
content-type: application/json
jamf-preview: true
{"totalCount":3,"results":[{"id":"com.anthropic.claudecode",…

$ curl -D - .../ai/governance/policies/v1/policies
HTTP/2 200
jamf-preview: true
{"totalCount":2,"results":[…
```

Two operations were probed rather than one — a collection and an item — so a
header attached to a single handler rather than to the product could not pass.

**No caller can see it and no generated-method test can either**: the
transport discards response headers on a success. That is why
`TestAcceptance_AiGovernancePreviewHeader` reaches through
`Transport().HTTPClient()` and stamps the scope header itself from
`Client.Scope()` — `setScopeHeader` runs inside `Do`, not in a RoundTripper,
so a raw request through the OAuth client carries the bearer but not the
scope. The test **asserts** the header instead of logging it: the day it stops
arriving is the day these endpoints have graduated out of preview, and that
should fail loudly and send the reader to the package table.

The same build made the preview state structured — `x-preview: true` per
operation, where before there was only a document-level flag and prose — and
prefixed all twelve summaries with `Preview - `. Since the summary becomes the
method's godoc sentence, that prefix is the reason the generator now carries
preview as its own doc line; mechanism in
[INGEST-HISTORY.md](INGEST-HISTORY.md) (v2192). It also deleted
`x-preview-owners: [ai-policy-builder-backend]`, an internal service name
`api/ai_governance_policies_api.json` had been publishing.

The whole read and write lane was re-run at v2192 and is unchanged: 3 tools, 2
policies, all twelve read rejections with their recorded codes, the
`GetPolicyDeployment` blueprint-reference defect below still reporting 0, and
the full write lifecycle — create, `409 NO_DRAFT_TO_PUBLISH`, wholesale
settings replacement, both `If-Match` forms conflicting on a stale version,
rename, archive-then-404 — passing whole.

### v2121's optimistic-concurrency mechanism is live, and the SDK cannot reach half of it (2026-09-09)

v2121 adds an ETag/If-Match concurrency protocol to the policies API:
`PolicyDetail.version` (nullable `int64`), an `ETag` response header on the
detail `GET`, an `If-Match` request header on `PATCH`, and a `409` on that
`PATCH`. Every part of it is enforced on the wire — probed on the EU
environment `<jsc-tenant-b>` with `GET /v1/policies` at 200 as the control in the
same invocation.

**The read half only works for documents created after the rollout, exactly as
the spec says.** Both pre-existing policies on that environment answer
`"version": null` and send **no** `ETag` header at all. A policy created during
the probe answered:

```
$ curl -D - .../ai/governance/policies/v1/policies/b53d619a-…
HTTP/2 200
etag: "0"
jamf-preview: true
…  "version": 0
```

So `version: null` is not "the field is unpopulated" — it is a legacy document
with no ETag to supply, and a caller cannot make a conditional update to one.

**The write half, on that same new policy.** Re-probed with a second policy to
settle the validator forms, which the first pass had left ambiguous:

| `If-Match` | status | body |
|---|---|---|
| `3` (bare, current) | **204** | version → 4 |
| `"3"` (strong, current) | **204** | version increments |
| `W/"3"` (weak, current) | **204** | version increments |
| `"1", "2"` (list) | **400** | `VALIDATION_FAILED` / "Invalid request" |

**The server compares the number and tolerates all three validator forms**, so a
caller needs no ETag quoting: `strconv.FormatInt(*policy.Version, 10)` is a
valid precondition. That is what makes a plain `string` argument safe, and
`TestAcceptance_AiGovernancePolicyLifecycle/If-Match_makes_the_update_conditional`
asserts all three so the SDK notices if the tolerance narrows. Only a
comma-separated list — legal HTTP — is refused.

**And the stale cases:**

| `If-Match` | status | body |
|---|---|---|
| `"999"` | **409** | `POLICY_VERSION_CONFLICT` — "Policy was modified by another request; reload and retry with the current version" |
| `W/"999"` | **409** | same. Ambiguous on its own — a rejected form and a stale one look alike here, which is why the table above re-probed `W/"3"` against the *current* version |
| `"0"` (current) | **204** | version → 1, `ETag: "1"` on the next `GET` |
| `*` | **204** | unconditional; version → 2 |
| absent | **204** | unconditional; version → 3 |
| `garbage` | **400** | `VALIDATION_FAILED` / "Invalid request" — the header is parsed, not ignored |

**Every `PATCH` increments `version`, whether or not it changes anything** —
1 → 2 → 3 above were all the same stored body. Publishing does not touch it, so
`version` and `currentVersionNumber` are independent counters on the same
document.

**Validation ordering on `PATCH` is body → If-Match syntax → resource
resolution → precondition.** A bogus `policyId` with an invalid body answers 400
`VALIDATION_FAILED` naming `schemaVersion`/`settings`; the same bogus id with a
*valid* body answers 404 `POLICY_NOT_FOUND` for every syntactically valid
`If-Match`, and 400 for `garbage`. So the field constraints are probeable
without a policy, and only the 409 needs a real one.

**~~The SDK cannot send `If-Match`.~~ — implemented 2026-09-09.**
`tools/generate` had no concept of `in: header` parameters: it never inspected
a parameter's `In`, so a `params` entry for `If-Match` would have matched the
spec, passed every guard and been emitted as a **query** key the server
ignores — turning a conditional update into an unconditional one with nothing
failing anywhere. `WithHeaders` was no help either, being per-client while the
value changes per request.

It now has a `headerParams` config key, `UpdatePolicy` takes an `ifMatch`
string, and the request routes through `Transport.DoWithOptions`. Mechanism,
the four refusals, and why the key is separate from `params`:
[STYLE.md](STYLE.md#header-parameters). Three other latent header parameters
came with it — `Accept` on export-report and `Accept-Language` on both
account-preferences operations, recorded above.

`Jamf-Preview: true` is now declared on every 2xx of all 12 operations and is
present on the wire. `ApiError.httpStatus` is declared required at v2121 and the
wire has always sent it — every error body quoted in this section carries it.

The probe policy was deleted (`DELETE` 204, `GET` 404 after) and the list
re-read at the original two rows.


**The published path was wrong in every variant and the gateway was the
authority — ~~fixed upstream at v1877~~.** The spec declared
`servers: …/api/ai-governance/policies` while the tyk listen_path is
`/api/ai/governance/policies`, with slashes: the generated form returned 200 with
real data and the spec's hyphenated form `404 page not found`. Reported upstream
and corrected in v1877 (`external/ai-governance`, and `_permissions/routes.yaml`'s
domain key with it) — the whole build was that one line. **Nothing in the SDK
changed**, because the transport never reads `servers`; the only generated diff
was the URL string inside the published `api/ai_governance_policies_api.json`.
The lesson stands even though the instance is closed: the gateway is the
authority, and a `servers` block is not evidence.

**The package is `aigovernance`, not `aigovernancepolicies`, and the gateway
settles that too:** `…/ai/governance/visibility/v1/policies` answers **403**
(routed namespace, no policy rule) while the bare `…/ai/governance/v1/policies`
answers **404 page not found**. Those two answers distinguish "routed but
ungranted" from "no such namespace", and they are the basis for expecting
Visibility to land as a second spec in this package. ~~It still has no spec.~~
v2414 published one; see below.

`X-Environment-Id` is `required: true`. **A malformed value is a 500, not a 400**:
a well-formed unknown UUID correctly gives `404 ENVIRONMENT_NOT_FOUND`,
`not-a-uuid` gives `500`, and sending `X-Tenant-Id` as well makes the tenant
header win and the request fail `403 OWNERSHIP_FORBIDDEN`.

### Three real defects (full-surface probe, 2026-08-30)

1. **`GET /v1/policies/{id}/deployment` is non-functional — it always returns
   `{"blueprints":[]}`.** Confirmed three ways, including a blueprint created for
   the probe referencing a freshly published policy. The blueprints service *does*
   resolve the link — referencing a nonexistent policy version is refused
   `400 POLICY_VERSION_NOT_FOUND` on
   `steps[0].components[0].configuration.policies[0].policyId` — so the reference
   exists and the AI-governance side is not reading it. This is the endpoint's
   entire purpose. `TestAcceptance_AiGovernanceDeploymentReportsReferencingBlueprints`
   cross-references the two APIs off existing state and **fails when the endpoint
   starts working**. Do not weaken it to a skip: an empty 200 is exactly the kind
   of answer that goes unnoticed.
2. **Archiving a blueprint-referenced policy succeeds (204)** and leaves the
   blueprint pointing at a policy nothing can read. No referential guard — the
   opposite of Security Cloud's `*_REFERENCED_BY_*` 409s.
3. **Archive is not a readable soft delete.** The spec calls it a soft delete
   retaining published versions "for audit trail integrity". On the wire the
   parent becomes **unreachable** — `GET`, `PATCH`, `publish` and a second
   `DELETE` all 404, and the policy leaves the list — while `/versions`,
   `/versions/{n}` and `/deployment` keep answering 200. So the parent 404s and
   its children 200, `status: ARCHIVED` is a value **no caller can ever read**
   (making `PolicySummaryStatusArchived` unobservable), the audit trail is
   reachable only via an id the caller must already hold, and `DELETE` is not
   idempotent. Every create therefore leaves a permanent row.

### Behaviours a consumer must know, neither in the spec

- **`PATCH` replaces `settings` wholesale — it does not merge.** A patch carrying
  only `permissions.defaultMode` wiped the stored `permissions.allow`/`deny` and
  `env`. Load-bearing for any read-modify-write caller.
- **`hasDraft` is a diff against the published version's `settings`, not a record
  that an update happened.** Publish `{}`, patch a key in → true; patch back to
  `{}` → **false again**, though both PATCHes returned 204 and both bumped the
  write counter. A reconciler that patches then publishes only when `hasDraft` is
  true will silently skip, and calling publish regardless is
  `409 NO_DRAFT_TO_PUBLISH` rather than a no-op.
- **Publishing does not deploy anything.** `POST /publish` freezes the draft into
  an immutable version row and nothing more; a policy reaches a device only by
  being referenced from a blueprint's `com.jamf.ai-governance` component *and*
  that blueprint being deployed. A separate `JAMFPLATFORM_AIGOV_PUBLISH_OK` gate,
  justified as "publishing DEPLOYS an AI policy", was therefore protecting against
  nothing and kept the publish path unexercised; it is folded into
  `JAMFPLATFORM_AIGOV_WRITE_OK`.
- Unknown `settings` keys are **accepted** (the vendor schemas do not set
  `additionalProperties: false` at the root) and persist into the published version.

### Params and errors

- **`schema-drift` is a switch, not a boolean filter.** `true` narrows to drifted
  policies; `false` returns **everything**, drifted included. So the only relation
  a test can assert is subset. `schema-drift=banana` is silently treated as false
  while `page=-1` correctly 400s.
- **Only the first `sort` criterion is validated or applied.** `sort=bogus:asc`
  alone is a 400, but `sort=name:asc,bogus:desc` is 200. `sort=name:sideways` is
  accepted too. The SDK comma-joins the slice, which is not the spec's
  `explode: true` form but is immaterial given only element zero is read.
- Errors report `field: "pageSize"` — the internal camelCase name, not the wire
  key `page-size`.
- **Status contract, worth relying on:** `400 VALIDATION_FAILED` for a missing or
  blank required member (one detail per field), `422` for a semantic failure
  (`TOOL_ID_UNKNOWN`, `SCHEMA_VERSION_UNKNOWN`, `SCHEMA_VALIDATION_FAILED`),
  `409 NO_DRAFT_TO_PUBLISH`, `404 POLICY_NOT_FOUND`/`VERSION_NOT_FOUND`.
  `GET /v1/tools/{id}/schemas/{ver}` answers **422** for an unknown version
  although the operation declares only 200/401/403/404. A non-UUID `policyId` is a
  **404**, not a 400, so status cannot detect a malformed id.
- `SCHEMA_VALIDATION_FAILED` sets `field` to a **JSON Pointer relative to
  `settings`** (`/permissions/defaultMode`), not the documented dot-path. A blank
  `name` yields the raw Bean Validation regex `must match ".*\S.*"`.
- `PolicyDetail` carries an **undeclared `version` integer** — 0 on create,
  incrementing on every write, `null` on UI-created rows. A write counter,
  unreachable from Go, probably meant to be internal.
- Two 401 dialects: the gateway's plain-text `Authentication failed` for a bad
  token, versus JSON `{"httpStatus":401,"message":"unauthorized access"}` for no
  header at all — the latter carrying no `errors` array, so `Details()` parses
  nothing.
- Actor IDs leak the internal issuer
  an internal Jamf M2M realm URL, and the blueprints create
  `href` leaks an internal gateway service hostname.

---

### AI Visibility is published and ungrantable (2026-10-02)

v2414 published `external/ai-visibility` (`AI Visibility - Preview`, 0.1.0):
24 `GET` operations under `/ai/governance/visibility/v1` (devices, tools,
launchers, commands — each with list, count, stats and item reads — plus
alerts), every one `x-preview` and `ai-visibility:read`, `x-scope-types:
[environment]`. `_permissions` gained the `ai-visibility` capability and all 24
routes. EU environment credential, one fresh token, one invocation:

| request | answer |
|---|---|
| `GET /ai/governance/policies/v1/policies` (control) | 200, `totalCount: 2` |
| `GET /ai/governance/visibility/v1/tools` | `403 BAD_PERMISSIONS`, ×2 |
| `GET /ai/governance/visibility/v1/bogus` | `403 BAD_PERMISSIONS` |
| `GET /ai/governance/nonsense/v1/x` | `404 page not found` (plain text) |

So the namespace is mounted, and a real path and a bogus one get the same
refusal. The published permissions map (re-fetched the same day,
byte-identical to the committed snapshot) has no `ai-visibility` capability,
and the API-integration UI offers no new permission to grant, so the
credential cannot be given the privilege the spec requires. The token is
opaque (`scope: ""`), so the grant is not observable from the client.
Recorded in `knownUnmapped`. Ingest it when the capability is grantable, as a
second spec in `aigovernance`, and add the capability to the permissions map
check in the same change.

## Audit (`audit`) — environment scope, blocked on a grant

Generated, compiled and typed correctly; **every call is refused**, and the SDK is
not at fault.

A prod gateway API-definition change (2026-08-28, *"TRIVIAL Audit Service is
Environment scoped only"*, all three prod regions plus dev and stage) changed
`platform-audit-service`:

| key | before | after |
|---|---|---|
| `request-context-allowed-sources` | `[token, path]` | **`[token, path, header]`** |
| `request-context-types` | `[environment, organization]` | **`[environment]`** |

That fixed both halves of the original diagnosis. The original 400 came from the
gateway's request-context resolution: an external-M2M token carries no tenant,
environment or organization claim, so the resolver falls through to a server-side
organization lookup — but only when the route declares exactly one request-context
type and that type is `organization`. licensing/partners/sso declare exactly
`[organization]` and work; audit declared two entries, so the
fallback never fired.

Re-probed 2026-08-29 on **two separate** environment credentials, control
(`GET /blueprints/v1/blueprints` → 200) in the same invocation:

| credential | request | result |
|---|---|---|
| environment (eu) | `GET /audit/v1/audit` + `X-Environment-Id` | **403 BAD_PERMISSIONS** |
| environment (eu) | `GET /audit/v1/audit/sources` + `X-Environment-Id` | **403** |
| organization (us) | `GET /audit/v1/audit`, no header | `400 REQUEST_CONTEXT_NOT_PROVIDED` |
| organization (us) | `GET /audit/v1/audit` + `X-Organization-Id` | `400 INVALID_REQUEST_CONTEXT_TYPE` |

**The gateway now says what it wants, in as many words:** *"Request context type
'organization' is invalid. Expected any of 'environment'."* So the context half is
fixed and the remaining 403 is pure authorization. The audit policy (20
lines after the 2026-08-28 *"TRIVIAL Remove organization scoping from Audit"* change, same
day as the tyk change) confirms it independently: environment-only,
`environmentId != ""`, gated on `read:env:audit` or `audit:read`. It also confirms
the path prefix is `/v1/audit/…` — an earlier probe here guessed `/v1/events`.

**What audit needs is an environment-scoped credential granted `audit:read`.** No
SDK change, no gateway change. Two separate credentials now lack it, making it a
provisioning gap rather than a quirk of one integration — and since the token is
opaque with an empty `scope`, no caller can confirm this from the API at all.

### Re-probed 2026-09-01 on a third credential, with live controls — still ungranted

The strongest version of this diagnosis so far, because the credential is
demonstrably granted plenty else in the *same invocation*:

| credential / environment | request | result |
|---|---|---|
| environment (eu), own env `<jsc-tenant-b>` | `GET /devices/v1/devices` | **200** — real devices |
| environment (eu), own env `<jsc-tenant-b>` | `GET /blueprints/v1/blueprints` | **200** |
| environment (eu), own env `<jsc-tenant-b>` | `GET /ai/governance/policies/v1/policies` | **200** — 2 policies |
| environment (eu), own env `<jsc-tenant-b>` | `GET /audit/v1/bogus-xyz` | 403 `BAD_PERMISSIONS` |
| environment (eu), own env `<jsc-tenant-b>` | `GET /audit/v1/audit`, `/audit/v1/audit/sources`, `/audit/v1/audit/transactions/{bogus}`, `/audit/v1/audit/resources/{bogus}/lineage` | **403 `BAD_PERMISSIONS`** — all four |
| organization (us) cred 2, own env `<env-a>` | `GET /audit/v1/audit`, `/audit/v1/audit/sources` | **403 `BAD_PERMISSIONS`** |

**The audit namespace is mounted** — a bogus path under it answers 403, while a
nonexistent namespace answers `404 page not found`, which is the routed/unrouted
distinction. **All four generated operations are refused identically, and
identically to a path that does not exist**, so status alone cannot tell a real
audit path from a typo.

So it is now three credentials across two organizations and two regions, each
using an environment it owns, all 403. Since the audit policy *is*
authored (gated on `read:env:audit` / `audit:read`), the missing piece remains the
capability grant on the credential, not the rule.

**Re-checked 2026-09-02 across both repos: nothing has moved, and one plausible
hypothesis is foreclosed.** Only two changes have touched the prod audit-service
definition since 2026-08-28 — one on 2026-08-28 ("Audit Service is Environment
scoped only", which added `header` to `request-context-allowed-sources` and
**removed `organization`** from `request-context-types`) and one on 2026-09-01 (the
plugin-bundle bump that hit every prod product) — and neither changes
grantability. On the OPA side the audit policy is unchanged since
that 2026-08-28 change, which deleted the organization `allow` block two minutes
before the matching tyk change; the surviving block accepts an `em2m` subject
with a non-empty `environmentId` and `environmentPermissions` holding
`read:env:audit` or `audit:read`. So both halves independently say
environment-only, and both say the rule is not the blocker.

**The foreclosed hypothesis: plan membership.**
`platform-audit-service-external-*` is absent from
`prod/plans/default-external.yaml` while the three securitycloud external APIs
are present — which looks like the cause and is not. 99 of the 201
`external-*`-tagged prod ApiDefinitions are absent from that plan, including
`jamf-pro-external-api-use1` and `jamf-pro-external-capi-use1`, which demonstrably
work for external M2M. Plan membership is not the gate for a
`use_go_plugin_auth` API. Do not spend another pass on it.

### The gateway's refusal layers, fully separated (2026-09-01)

Established while chasing the above; each code names exactly one layer, which is
what makes a refusal diagnosable without two credentials:

| answer | layer |
|---|---|
| `401` plain text | no or invalid token |
| `404 page not found` | namespace not mounted (or an `/api` prefix) |
| `404 ENVIRONMENT_NOT_FOUND` | the environment does not exist — **fires even on a bogus path inside a mounted namespace**, so it precedes OPA |
| `403 OWNERSHIP_FORBIDDEN` | the environment exists but the credential's organization does not own it |
| `403 BAD_PERMISSIONS` | OPA deny. Also what a **bogus path inside a routed namespace** returns, which makes it the cheap control |
| `400 REQUEST_CONTEXT_NOT_PROVIDED` | routed and granted, scope header absent |
| `404 TENANT_NOT_FOUND` | environment exists and is owned, but has no tenant behind it |
| `502 service_unavailable` | past auth *and* OPA; upstream unreachable — **evidence of a grant, not of a missing one** |

Two consequences worth keeping:

- **Ownership is checked before capability**, so a foreign `X-Environment-Id`
  masks whether the credential holds the grant. A 403 cannot be classified until
  the scope is known to belong to the credential — which is how `<env-b>` and
  `<env-a>` were first misread.
- **Report upstream: the ordering is not uniform across namespaces, and two of
  them leak environment existence.** With a credential owning *none* of the
  environments below, `audit` refuses on ownership while `blueprints` and
  `devices` answer past it and disclose the environment's tenant state:

  | environment | `audit` | `blueprints` / `devices` |
  |---|---|---|
  | `<env-a>` (exists, unowned, no tenant) | `403 OWNERSHIP_FORBIDDEN` | `404 TENANT_NOT_FOUND` |
  | `<env-b>`, all-zero UUID (do not exist) | `404 ENVIRONMENT_NOT_FOUND` | `404 ENVIRONMENT_NOT_FOUND` |

  So via blueprints or devices an unauthorized caller can distinguish "this
  environment ID exists" from "it does not", and learn whether it has a tenant,
  for an ID it has no rights to. `audit` demonstrates the correct behaviour.
  Low severity — environment IDs are UUIDs, so this confirms a known or guessed
  ID rather than enabling enumeration — but it is a real disclosure and the
  inconsistency is itself a defect.

**The path-scoping workaround this file once contemplated is confirmed
unnecessary. Do not add it.**

**Report upstream:** the audit spec's prose still says *"`audit:read` (environment
scope … or organization scope, when X-Environment-Id header not present)"*. The
organization half is dead as of 2026-08-28, and `scopes.yaml` in the same bundle
still lists `audit` under `organization` — two published artefacts advertising a
scope the gateway rejects.

`AuditEnvelope` is the SDK's first discriminator-less `oneOf` union. The spec says
it is discriminated *structurally* — a gateway event carrying
`actor` + `requestContext`, a service event carrying `data`, never mixed — so the
merged struct has the six shared base fields required and those three as pointers:
nil `Actor` means service event, nil `Data` means gateway event. **No discriminator
is synthesised**, deliberately: the nearest candidate is `auditSource`, an open
string whose own description says "e.g. `api-gateway`, `blueprints`, `ai-policy`",
so any mapping would rot the first time a new source appears.

### Audit transactions filter is routed and enforces its documented contract (2026-12-17)

`GET /audit/v1/audit/transactions` (`FilterAuditTransactions`, published at
v2709), on an EU environment credential granted `audit:read`, with
`GET /blueprints/v1/blueprints` at 200 and `GET /audit/v1/bogus-xyz` at
`403 BAD_PERMISSIONS` in the same invocation:

| request | result |
|---|---|
| `since` + `audit-source=api-gateway`, `page-size=2` | **200** `{"transactions":[{"txId":…,"events":[…]}],…}` |
| `since` only | **400** `MISSING_REQUIRED_FILTER` "At least one of actor, audit-source, audit-type, resource-id is required" |
| `audit-source` only | **400** `MISSING_REQUIRED_PARAMETER`, field `since` |
| `cursor=bogus` | **400** `INVALID_CURSOR`, field `cursor` |

So both refusals match `GET /v1/audit`'s, and the signature expresses neither.
A walk of the `blueprints` source since 2026-08-01 returned 107 transactions
with no repeated `txId`; a walk of `api-gateway` returned 53,363, which takes
over a minute, so `TestAcceptance_AuditFilterTransactions` prefers a non-gateway
source. The `503 QUERY_TIMEOUT` / `QUERY_CAPACITY` responses the spec declares
were not provoked. An organization credential is not probed here: audit stays
environment-only.

---

## Error dialects

Per-family behaviour of `Details()` / `FieldErrors()` / `Summary()`. The probes
validating this are in `acc_api_errors_test.go`.

| family | structured details | `Field` populated |
|---|---|---|
| Pro (JSON) | yes | **yes** — `name`, `id`, … |
| Devices / DeviceGroups / Blueprints / DeviceActions | yes | usually empty, so everything buckets under `""` |
| Compliance Benchmarks 404s | empty body or `errors: []` | n/a — `Summary` falls back to status text |
| Classic | **no** — Tomcat HTML error page, preserved in `Body` | n/a; do not HTML-scrape in the transport |
| DDM Report | n/a — returns an empty report for unknown devices rather than an error | n/a |

**Security Cloud is not one dialect.** DNS, ZTNA and UEM Connect return the
standard `{httpStatus, traceId, errors[]}`, DNS being the only one that populates
`field`/`id` (as nulls). Activation profiles return the same shape minus
`traceId`. Device groups return a different envelope entirely —
`{message, messageKey, messageParams, error, logref, statusCode}` — which parses
to nothing. **The status code is the only thing every Security Cloud service
populates, so branch on `HasStatus`, not on details.**

Rule for consumers doing field-attributed diagnostics (Terraform
`AddAttributeError`, CLI per-field output): iterate `FieldErrors()` and fall
through to a generic diagnostic when the field key is empty. That works across
every family.

---

## Rate limiting

**The gateway rate-limits as of 2026-10-14: 100 requests per second per
client ID, enforced by Tyk, answered with a `429` that carries no
`Retry-After`.** This supersedes the 2026-08-31 snapshot, when every response
carried `x-ratelimit-limit: 0` (Tyk's value for "disabled") and the 30-request
burst that recorded it never saw a 429.

**The thresholds are gateway configuration and can change without a spec or
SDK release, so nothing in the SDK may encode them** — only the header shape.
They are not in the gateway's config repository either: on its 2026-10-14
head every prod plan still carries `rate: -1`, `per: -1`, so the limit is
applied somewhere that repository does not show. Ask the gateway team where,
rather than reading it off the wire.

Wire evidence, `us` prod, one environment credential, from one client IP:

- **Idle, one request a second**, `GET /pro/v1/jamf-pro-version`: every 200
  carried

  ```
  x-ratelimit-limit: 100
  x-ratelimit-remaining: 19
  x-ratelimit-reset: <epoch seconds, about one second after the request>
  ```

  `devices`, `blueprints` and `ai/governance/policies` GETs carried the same
  three headers. A bogus path's `403 BAD_PERMISSIONS` and a bad bearer's `401`
  carried none, so the limiter runs after authentication and routing.
- **40 requests in rounds of 10 concurrent, about 30 inside one second**: all
  200. The lowest `remaining` was 12, and the values were not monotonic across
  concurrent responses (19, 14, 18, 13, …).
- **One burst of 120 concurrent requests, inside one to two seconds: exactly
  100 × 200 and 20 × 429.** Across the 200s, every `remaining` value from 19
  down to 0 appeared exactly five times.
- **Recovery was immediate.** A request about 20 seconds after the burst got 200
  with `remaining: 19`, and the edge did not block the IP.

The 429 — all twenty identical except for request identifiers:

```
HTTP/2 429
content-type: application/json
content-length: 38
x-generator: tyk.io
x-ratelimit-limit: 100
x-ratelimit-remaining: 0
x-ratelimit-reset: 1791988853
x-tyk-trace-id: <trace-id>
date: Wed, 14 Oct 2026 14:40:53 GMT
strict-transport-security: max-age=15768000
x-cache: Error from cloudfront
via: 1.1 <edge>.cloudfront.net (CloudFront)

{
    "error": "Rate Limit Exceeded"
}
```

What is established, and what is not:

- **Established: the 100, the 429's shape, and that it comes from the gateway.**
  `x-generator: tyk.io` and Tyk's default body, not the `ApiError` envelope,
  mean the request never reached the service, so this 429 is safe to retry
  for any method. A service's own 429 (below) did reach the service;
  `isRetryableWriteStatus` retries it on every method too, on the premise that
  a refusal for load has not acted on the request.
- **Established: there is no `Retry-After`.** `x-ratelimit-reset` is the only
  timing signal the server gives. It is in epoch seconds, and on the 429 it was
  the same second as `Date`. Both are whole seconds, so the window ends
  somewhere in the second after `reset`.
- **Established: the window is one second and the limit is per client ID.**
  The published platform documentation says so. Both are configuration: the
  SDK reads the limit off the headers and never encodes it. The window is
  the one assumption the ceiling makes (below), and only because it is
  published.

Consequences for the transport — `requestThrottle` in
`internal/client/throttle.go`:

- **Starts are paced on `remaining` and `reset`, by spreading what is left
  across what is left of the window.** Each start comes at least
  (time until reset) / (estimated remaining) after the previous one: a few
  milliseconds with the budget nearly full, which leaves concurrency alone, and
  growing as it drains. At an estimate of 0, starts wait for the window to end.
  The estimate is the `remaining` from the most recently *started* request that
  has answered, minus every request started after it, which covers the
  client's own in-flight requests; responses from older requests are ignored.
- **A ceiling read from `x-ratelimit-limit` spaces every start by
  `(1s + 1s/4) / limit`** — 12.5ms, or 80 a second, at today's 100 — once any
  response has reported the limit. The last positive value wins; Tyk's 0
  (disabled) sets nothing. The budget gate alone is not enough against a
  one-second window, for two reasons on this page: reset and `Date` are whole
  seconds, so the time until reset reads 0 for most of the window and there is
  nothing to spread across; and `remaining` is not the global budget (each
  value from 19 to 0 appears five times in a window of 100).
- **The interval, the ceiling and the budget combine as the stricter gap,
  never the sum.** Each is measured from the same base, the start after any
  hold. Before v1.6.1 the interval moved the start and the budget then
  measured from it, so the two gaps added.
- **A gateway 429 holds every goroutine until the window ends**, and no later
  response lifts the hold. The published guidance's first step on a 429 is to
  stop sending from that client, and a limiter that counts refused requests in
  its window would otherwise keep refusing a concurrent client for as long as
  its other goroutines kept sending.
- **A success reporting `remaining: 0` is ignored.** A limiter that reports 0 on
  every response would otherwise stall the client completely. The cost of
  ignoring a genuine 0 is one 429, which sets the hold.
- **With no `Retry-After`, `x-ratelimit-reset` is also what the refused request
  itself waits on.** See `jamfBackoff`.
- **What it cannot prevent:** the first burst before any response has carried
  the headers, and a small overshoot when several processes share one client
  ID, since each sees the others' spending one round trip late. Both end in the
  hold, not a lockout.
- **The ceiling, not the interval, is what keeps an interval-0 caller under
  the limit** — the Terraform provider sets it to 0. The default
  `WithMinRequestInterval` of 100ms (10 starts a second) is unchanged. It was
  never a rate-limit control: it came in with the removal of the transport's
  eventual-consistency retry, as a cushion between a write and what follows.
  Whether it earns its cost there is a separate question from rate limiting.

**Live evidence for the ceiling, EU prod, one environment credential,
2026-10-16.** 300 × `GET /pro/v1/jamf-pro-version` from 60 concurrent workers
through one client, a control request first in the same invocation:

| client | interval | retries | result |
|---|---|---|---|
| jamf-cli, a port of v1.6.0's throttle with no interval | — | on | 309 requests sent, 9 × 429, 149 starts in one wall second |
| jamf-cli, same, with the ceiling | — | on | 300 sent, 0 × 429 |
| SDK v1.6.0 | 0 | off | 281 × 200, **19 × 429** |
| SDK v1.6.1 (this change) | 0 | off | 300 × 200, **0 × 429**, 3.7s |

With retries off every 429 surfaces, so the SDK rows count refusals directly.
The v1.6.0 run had up to 199 completions in one wall second.

**First spec declaration of a 429, at GitOps v2209 (2026-09-17), and it is not
the gateway's.** `GET /v1/blueprints/{blueprintId}/report` gained a declared
`429` bodied with `ApiError` and described as *"The reporting is overloaded,
retry the request later"* — a service-level backpressure signal from the
blueprints reporting component, not Tyk. That is the whole of v2209's delta.
`pro` (three operations, *"Rate limit exceeded"*) and the Security Cloud specs
(a shared `RateLimited` response) also declare 429s on some operations. The
gateway's limit applies to every operation, and no spec declares it that way.

**The report's 429 is real, and it carries no `Retry-After` either**
(2026-10-14). Ten concurrent `GET /v1/blueprints/<blueprint-id>/report` for one
deployed blueprint: 8 × 200 (`{"succeeded":1,"failed":0,"pending":0}`), taking
7.7–16.6s each, and 2 × 429:

```
HTTP/2 429
content-type: application/json
date: Wed, 14 Oct 2026 14:57:07 GMT
x-jamf-trace-id: <trace-id>
x-ratelimit-limit: 100
x-ratelimit-remaining: 18
x-ratelimit-reset: 1791989818
x-cache: Error from cloudfront

{"httpStatus":429,"traceId":"<trace-id>","errors":[{"id":null,"code":"TOO_MANY_REQUESTS","field":"","description":"The reporting data store is currently overloaded. Retry the request later."}]}
```

(Cache-control and security headers omitted.) The same ten requests to list
blueprints all returned 200 in 0.3–1.6s. Two facts here matter for the
transport:

- **The gateway stamps its `x-ratelimit-*` headers on a service's 429 too**,
  with `remaining` above 0 and a `reset` taken when the request *started* —
  here 9s before `Date`, because the request took 10s. So `remaining: 0` is
  what marks the gateway's own refusal, and `jamfBackoff` reads the reset only
  then. Otherwise an overloaded report would be retried about once a second
  with no backoff. A service 429 stays on the exponential curve.
- **No Jamf source observed sends `Retry-After`:** not the gateway, and not the
  only service whose 429 has been seen. The SDK still honours it, since
  `retryablehttp.DefaultBackoff` supplies that for free.

The load is concurrency, not request rate. Ten requests are far below the
gateway's limit and below what the SDK's 100ms pacing allows, but each report
holds the data store for seconds.

### Tyk enforced timeouts on smart-group writes

Not rate limiting, but found in the same config pass and shares the
retry-amplification concern. `prod/api-products/pro/api-definitions-*.yaml`
sets `hard_timeouts` on exactly two operations, in all three regions:

```yaml
hard_timeouts:
- method: POST
  path: "/v2/computer-groups/smart-groups"
  timeout: 180
- method: PUT
  path: "/v2/computer-groups/smart-groups/{id}"
  timeout: 180
```

These are *raised* ceilings — someone hit Tyk's default enforced timeout on
smart-group writes and pushed it to 180s, which is itself evidence the endpoint
struggles.

The PUT is in the transport's retryable set (idempotent method, see
`isRetryableWriteStatus`) and the POST is not. Retrying the PUT is **safe** —
`UpdateSmartComputerGroupV2`/`V3` carry no `VersionLock`, `If-Match` or ETag, so
there is no stale precondition to replay and the final state converges. But it
is expensive: the method expects `202 Accepted`, so the write is asynchronous
and a Tyk timeout means Tyk stopped waiting, not that the upstream declined the
work. A retry re-queues a recomputation that is probably still running, and
because each attempt can burn 180s of upstream work before Tyk cuts it, an
exhausted sequence is ~15 minutes of wall clock.

**A transport-level timeout on this path is no longer retried; a 504 *response* still
is.** Since send tracking (see [STYLE.md](STYLE.md#a-write-is-not-replayed-once-it-was-sent))
a request that was written in full and then timed out with no response is surfaced
after one attempt, for PUT as for POST. The 504 the gateway itself answers is a
status, not a transport error, and `isRetryableWriteStatus` still retries it on PUT,
so the amplification below survives for that case.

**This is the one endpoint the 2026-08-31 backoff change does not help.** That
change shortened the *waits* (1+2+4+8 = 15s); it did not shorten the attempts.
Not flagged `noRetry`, because the retry is correct and a genuine transient 504
on this path is worth recovering — and the transport cannot tell an enforced-timeout
504 from a transient one by status alone. Recorded so the latency is not a
surprise; revisit if the deterministic-timeout case turns out to be the common
one.

---

## Transport details established by probing

- **HTTP/2 end to end on the client side, for every namespace, in every region
  (2026-10-08).** `us`, `eu` and `apac` all negotiate `h2` by ALPN. One client
  sent the token exchange and then `pro`, `proclassic`, `devices`, `blueprints`,
  `securitycloud` and `audit` (environment credential), `licensing`, `partners` and
  `sso` (organization credential) and a nonsense namespace on each — 13 requests
  in all — and each credential's client held **one connection** for all of them,
  every response `HTTP/2.0`, whatever the status. The version is a
  property of the TLS connection to the edge, not of the path, so there is no
  namespace that behaves differently. The control in the same run, forcing
  HTTP/1.1, reported `HTTP/1.1`, so the detector can see the difference. No
  `alt-svc` is advertised, so there is nothing for an h3-capable client to move to.
  **This is the first hop only**: CloudFront to the gateway to the service may be
  HTTP/1.1, and an h2 PING is answered by the edge, not the origin.
- **The gateway answers h2 PINGs.** With `SendPingTimeout` and `PingTimeout` at 1s
  and a 6s idle gap — several pings — the connection survived and the next request
  reused it; an unanswered ping closes it. The no-ping control behaved the same, so
  the edge does not drop an idle connection inside that window.
- **The token endpoint and the API sit behind the same CloudFront distribution**
  (`via: … (CloudFront)`, `x-amz-cf-id` on both, and on a nonsense namespace). The
  token route is proxied by the gateway to the identity service with no per-route
  timeout in the gateway's API definitions; its global default is not in them.
- **A stalled token endpoint is not bounded by the caller's context.** With a 1s
  caller deadline and `/auth/token` held open, a call returned after 2m0s: two
  attempts at the then-default 60s header timeout, because x/oauth2 retries the other
  client-authentication style on any error. With the default removed the same stall
  tracked the server's, an 8s hold returning after 8s. See
  [STYLE.md](STYLE.md#request-lifetime-belongs-to-the-callers-context).
- **A page of a list walk is not retried on a 504; it is re-fetched smaller.**
  `ListAllPages` and `Transport.ListAllRaw` halve the page size on a server
  timeout (`IsServerTimeout`: a 504 or a client-side timeout), down to 100 rows,
  and resume from the rows already held. Above that floor their page requests
  skip the transport's 504 retry — re-sending the identical page asks for the
  work that just failed to finish. Every other request, and a page at the floor,
  keeps the retry. No transient 504 has been recorded on the gateway: the two
  observed are the 90s edge limit below and the JCDS refresh hold above, both
  deterministic. A 40-device environment could not produce one (2026-11-11).
- **Page-size ceilings of the lists that sat at the default of 100** (EU
  environment-scoped credentials, 2026-11-11, page-size 100 → 10000). A declared
  `maximum` is now read from the spec (`declaredPageSizeMax`), ahead of the
  family default:
  - `ai/governance/policies` list and versions: declared 500; **400
    `SCHEMA_VALIDATION_FAILED` at 501**. Now 500.
  - `pro /v1/users`: declared 1000; all 795 rows of a 795-row tenant at 1000, and
    no rejection up to 10000. Now 1000.
  - `uem-connect` sync runs: declared 100; **422 `VALIDATION_FAILED` at 101**.
    Stays 100.
  - `securitycloud /v1/ztna/apps`: nothing declared; **400 `INVALID_FIELD` "must
    be less than or equal to 1000" at 1001**. `maxPageSize: 1000` in config.
  - `compliance-benchmarks` rules: nothing declared, spec **default** 500, so
    the service pages at 500 unasked. `maxPageSize: 500` in config.
  - `audit` list (`/audit/v1/audit`, cursor): declared 200, now 200. **`400
    PAGE_SIZE_OUT_OF_RANGE` at 201**, and 200 is honoured: one 200-row request
    returned all 163 events of a 163-event window, and cursor walks at 10, 50,
    100 and 200 returned the same 163 unique rows (145 for a second source).
  - `device-groups` list: nothing declared. Seeded to 2106 groups (2026-11-11):
    every size to 2000 honoured, walks at 100 and 2000 return all 2106 unique
    rows. **Silently clamped at 2000 above it, and `hasNext` is then wrong**:
    page-size 5000 answers 2000 rows with `hasNext: false`, so a walk above the
    cap reports success with 106 rows missing. `maxPageSize: 2000`. Each page
    costs ~5s whatever its size.
  - `blueprints` list: nothing declared. Seeded to 2104 blueprints: every size
    to 2000 honoured, **silently clamped at 2000** above it. The service offsets
    by the clamped size, but `ListBlueprints` stops on a short page (`sizeCheck`),
    so any size above 2000 would return 2000 rows and stop. `maxPageSize: 2000`.
  - **Left at 100, deliberately:** blueprint components (a fixed catalogue of
    17), benchmark devices, both DDM reports and site objects. None rejected any
    size up to 10000, but none could be grown past 100 rows on a sandbox, so a
    silent clamp could not be ruled out — and the two clamps above show that a
    clamp is the norm on this gateway and that its `hasNext` cannot be trusted
    past one.
- **Reported, not reproduced: the edge answers 504 after 90s.** One field report
  from a downstream CLI: a 2000-row computer-inventory page fetched with curl and a
  10-minute client timeout returned a CloudFront HTML 504 at 90s, while a 1000-row
  page took 45s and succeeded. Consistent with a raised CloudFront origin-response
  timeout and with the gateway's own `hard_timeouts` above; not measured here
  because producing a >90s response needs a tenant large enough to do it.

- **Credentials in the base URL's userinfo (`https://user:pass@host/path`) never
  reach the wire.** `net/http` applies `URL.User` as Basic only when
  `Authorization` is empty, and both the token exchange and API calls already
  carry one. Inline userinfo is reported to work against other Jamf SDKs; here it
  is silently dropped with no error. `TestURLUserinfoIsNotSentAsBasicAuth`
  documents it.
- **A caller-supplied `Authorization` flips the token exchange to
  `AuthStyleInParams`**, because the caller's header takes the slot the client
  credential would use. Wire-verified 2026-08-26 that
  `us.apigw.jamf.com/auth/token` accepts body-form client credentials — a full
  proxied round trip returned `11.31.1`. Without the flip, x/oauth2's
  auto-detection still gets there but only after a rejected header-style attempt
  per fetch.
- **Relocation matches on the `Bearer ` scheme, not the request phase.** Both
  phases put something in `Authorization`: `oauth2.Transport` writes
  `Bearer <token>` on API calls, `clientcredentials` writes `Basic <id:secret>` on
  the token request. Moving the latter sends the client credential to a header the
  token endpoint does not read — authentication fails while the relocation looks
  like it worked.
- **A base URL carrying a path prefix cannot work against Jamf's gateways, and the
  failure lands on authentication.** `TokenURL` is `baseURL + "/auth/token"` with
  no normalisation, so `https://host/api` sends the exchange to `/api/auth/token`
  → 404, and the call fails during auth rather than on the request the caller
  made. Verified across all four combinations of {new, retired} host × {bare,
  `/api`-suffixed}. Prefixes *do* work against a caller's own reverse proxy that
  mounts both the token endpoint and the namespaces beneath it — `fakeProxy` in
  `internal/client/headers_test.go` exercises exactly that. This is why
  `annotateTokenError` special-cases **404** on the token exchange and names the
  base URL rather than the WAF/IP-allowlist cause it reports for other statuses.
- **A wrong base URL presents as a total 404 with working authentication**, which
  reads as a routing regression in the SDK rather than a config error: `/auth/token`
  sits at the root on both the GA and the retired host, so the exchange still
  succeeds while every API call 404s. This is the symptom every consumer will report
  at GA, since all of them have to change the host.
- **Tokens are portable across both gateway hosts** and `/auth/token` sits at the
  root on both; `{base}/api/auth/token` is 404 on both.
- **Region isolation is real despite one shared CloudFront distribution.** All
  three regional names resolve to `d2jmnb3kwds4a0`; routing is by Host header. An
  EU credential gets 200 on `eu.` and **`401 Authentication failed`** on `us.` and
  `apac.` — the same body a wrong secret gives, so a wrong-region base URL is
  indistinguishable from a bad credential from the error alone.
- **One credential set reaches one product.** A Security Cloud client answers 403
  on `/api/pro` and a Jamf Pro client answers 403 on `/api/securitycloud`. A single
  `Client` cannot span products however many tenant IDs it holds — hence no
  per-namespace tenant override, and in Terraform a provider alias per credential.
- **Scope headers must match the credential.** An environment credential sending
  `X-Tenant-Id` gets `403 OWNERSHIP_FORBIDDEN` / *"Tenant 'x' is not part of your
  organization"*, and a tenant credential sending `X-Environment-Id` gets the
  mirror image, even when both IDs belong to the same customer.
  `TestAcceptance_EnvironmentScopeMismatch` asserts **both** directions — the
  mismatch is the half worth testing, because it is what stops a consumer treating
  the options as interchangeable spellings.
- Environment scope reaches `blueprints`, `devices`, `pro`, `proclassic`,
  `securitycloud`, `compliance-benchmarks` and `ai-governance`; read-only probes
  returned real data from all of them on 2026-08-25. `audit` is the **one** spec
  this SDK generates that declares `X-Environment-Id` on every operation; every
  other declares `X-Tenant-Id`.
- **`request-context-types` absent means unrestricted, not tenant-only.** It is
  absent for jamf-pro, securitycloud and blueprints, and present only on `account`
  (`[organization]`) and `audit` (`[environment]`). Two traps while establishing
  that: `prod/api-products/pro/` is the **`/ui/jamfpro/`** definition and has no
  `header` source — the external one is
  `prod/api-products/jamf-pro/api-definitions-external-*.yaml`, found by grepping
  for `listen_path: /api/pro/`, not by directory name.

### v2056 withdrew organization scope from the spec, and the wire agrees (2026-09-03)

The spec has caught up with the gateway. `x-scope-types` goes
`[environment, organization]` → `[environment]`, `X-Environment-Id` flips
`required: false` → `true` and loses the sentence offering the header-less
organization form, and `_permissions` agrees on both halves: `routes.yaml` drops
the four `audit:read` routes typed `organization`, and `scopes.yaml` drops the
whole `organization` block, leaving `environment` as its only top-level key.

The probe that matters is the **control**, because "an organization credential
is refused" has two explanations and only one of them is about audit:

| credential | request | result |
|---|---|---|
| organization (`<org-a>`, us), no scope header | `GET /licensing/v1/licenses` | **200** — 16 real licence rows |
| organization (`<org-a>`, us), no scope header | `GET /audit/v1/audit/sources` | **400** `REQUEST_CONTEXT_NOT_PROVIDED` |
| environment (`<jsc-tenant-b>`, eu), `X-Environment-Id` | `GET /audit/v1/audit/sources` | **200** — `api-gateway`, `blueprints`, `ai-policy`, all `hasEvents: true` |
| environment (`<jsc-tenant-b>`, eu), **no** scope header | `GET /audit/v1/audit/sources` | **400** `REQUEST_CONTEXT_NOT_PROVIDED` |
| organization (`<org-a>`, us), no scope header | `GET /audit/v1/bogus-control` | **400** `REQUEST_CONTEXT_NOT_PROVIDED` |

```json
{"httpStatus":400,"traceId":"8997900a14884822ef2e455a4ba86800","errors":[
  {"code":"REQUEST_CONTEXT_NOT_PROVIDED","field":"","description":"The request context could not be detected.","id":""}]}
```

Row 1 is what rules out "that credential is not organization-scoped": it
resolves an organization from the token with no header and reads a genuinely
organization-scoped API. So the refusal on row 2 is audit declining
organization scope, not the credential failing to establish one. Row 4 confirms
`required: true` is right rather than merely tightened documentation.

Row 5 is the limit of the probe: **the scope check runs before routing**, so a
path that does not exist in the namespace returns the identical body. This
probe therefore establishes that audit cannot be reached without an
environment header — it does not establish anything audit-specific about the
`organization` value, and no probe through this gateway can.

### The published permissions map, cross-checked against the whole registry (2026-09-03)

`TestScopedPrivilegesUseGAVocabulary` now parses a committed snapshot of
developer.jamf.com's permissions map instead of a hand-typed transcription of
it, and checks all **337** distinct generated `{capability}:{action}`
identifiers against it. Result: **it declares every one, action for action**, so
`permissionsMapExceptions` is empty. That is the first machine-checked
corroboration of the specs' `x-required-privileges` by a source not derived from
them — `_permissions/routes.yaml` is generated from those same extensions, so
its agreement has always been tautological.

Most valuable where it is most needed: the map's *Organization management scope*
section declares `licensing:{r}`, `deal-registration:{c,r}`,
`distributor-actions:{c,r,u}`, `sso-connections:{c,r,u,d}` and
`sso-domains:{c,r,u,d}` — all eighteen `account` privileges that no published
spec carries and `config.json` supplies by hand.

**Two coverage gaps came out of the other direction**, where the map declares
something the SDK's surface never uses. Neither is a defect in the SDK, and both
are worth reporting:

- **`deal-registration:create` has no endpoint.** The map declares
  `deal-registration:{c,r}`, but `external/account-partners` declares only
  `GET /v1/deal-registrations`. So the gateway's capability model carries a deal
  registration *create* that the published spec does not — in the package whose
  privilege publishing is already known to be broken.
- **`devices:delete` has no endpoint either**, and here the SDK's answer looks
  like the better one: Classic's `DELETE /computers/id/{id}` declares
  `destructive-device-actions:execute`, not `devices:delete`. Either the map
  declares an action the gateway never enforces, or a device-delete endpoint
  exists that the whitelist does not reach.

Seven further capabilities are declared and unreached —
`detection-analytics`, `prevent-lists`, `protection-plans`,
`security-audit-log`, `threat-alerts`, `threat-definition-versions`,
`unified-logging-filters`. All seven are Jamf Protect, addressed through its
GraphQL API rather than by path (their Endpoints cells list operation names like
`listThreatAlerts`), so their absence is correct and not a gap.

One trap, recorded because it produced a false report before the check was
written: **a capability is declared across as many rows as its resources need**,
and the rows must be unioned. `compliance-benchmarks` appears twice — `{c,r,d}`
over `/benchmarks`, `{r}` over `/baselines` — and a parser keeping only the last
row reports the spec's `compliance-benchmarks:create` and `:delete` as
undeclared. They are declared. `parsePermissionsMap` unions, and
`TestParsePermissionsMapUnionsRowsForOneCapability` pins it.

### The organization credential's own capability map (2026-09-03)

Incidental to the above and useful for the `account` holds: on organization
tenant `<org-a>` the grant is partial, and the split is per capability rather
than per spec.

| request | result |
|---|---|
| `GET /licensing/v1/licenses` | **200** — 16 rows |
| `GET /sso/v1/connections` | **200** — 5 connections |
| `GET /partners/v1/partners` | **403** `BAD_PERMISSIONS` |
| `GET /sso/v1/domain-allocations` | **403** `BAD_PERMISSIONS` |

Two consequences:

- **The `account-licensing` hold stands, re-established on a second
  organization tenant.** `type` is populated on 16/16 rows here too, and
  `licenseType` on 8/16 — so they are distinct fields, not a rename, and
  v1872's removal of `type` would still be a silent regression.
- **The `account-sso` hold could not be re-probed.**
  `DomainAllocationConnection.authZeroRegion` lives on
  `/sso/v1/domain-allocations`, which this credential cannot reach while
  `/sso/v1/connections` answers 200 in the same session — an ungranted
  capability (`sso-domains`), not an absent endpoint. Note the published
  permissions map types those as two capabilities,
  `sso-connections:{c,r,u,d}` and `sso-domains:{c,r,u,d}`, which is exactly
  the split observed. Lifting that hold needs a credential holding
  `sso-domains`.

The token is opaque — 342 characters, not a JWT — so none of this is readable
from the credential itself; it has to be probed.

---

## Apple App Store lookup (`appstore`) — not a Jamf service

`GET https://uclient-api.itunes.apple.com/WebObjects/MZStorePlatform.woa/wa/lookup?version=2&p=mdm-lockup&caller=MDM`,
unauthenticated. Probed 2026-10-16 from the US and GB storefronts; each miss
below was paired with a known-good id (Pages `361309726`, Xcode `497799835`) in
the same run. The captured bodies are `appstore/testdata/`.

- **Every answer is `200`**, including a non-numeric id (`id=abc`), a retired id,
  an iOS-only app asked for as `macappstore`, and an unknown bundle identifier.
  A miss is `"results": {}` with the storefront still in `meta`.
- **`bundleId=` is a lookup key, matched case-insensitively.** `COM.APPLE.PAGES`
  finds Pages; `results` is keyed by the request's spelling and the listing's own
  `bundleId` carries Apple's (`com.apple.Pages`).
- **`id=` takes a comma list**, and a list with one miss returns only the hit,
  with nothing marking the miss.
- **`platform=macappstore` filters and switches flavour.** An iOS-only app
  (Things 3 for iPhone, `904237743`) is empty; a universal app (Pages) returns a
  different icon, description, `whatsNew`, offer `externalId` and
  `requirementsString`. `bundleId` + `macappstore` behaves the same.
  `enterprisestore`, `volumestore`, an absent value and a garbage value all
  return the iPhone and iPad flavour. `minimumOSVersion` and `kind` do not
  switch: Pages' Mac flavour still reports `kind: iosSoftware`; only a Mac-only
  id reports `desktopApp`.
- **An unrecognised `cc` silently falls back to the US storefront** (`cc=xx`
  returns Pages from `meta.storefront.cc: "US"`), so the storefront has to be
  compared with the request. `l` is negotiated: `cc=gb&l=fr` answers `en-gb`.
  `url` carries the storefront path (`/gb/`), and Mac-only listings end `?mt=12`.
- **Apple merged some Mac apps into their iOS listing.** The old Mac Pages id
  `409201541` is empty everywhere; Pages is `361309726` on both platforms.
- **`volumestore` adds a second offer with `quantity: 20`** (the education
  tier), otherwise identical. Free is `price: 0` / `type: "get"`; paid is
  `type: "buy"` (Things 3 for Mac, `$49.99`).
- **`artwork` was an object in every listing probed**, its `url` a template
  ending `{w}x{h}bb.{f}`. Filling it with `512x512bb.png` answers
  `200 image/png` at exactly 512×512 for Pages in both flavours and for Xcode;
  `1024x1024bb.png` and `512x512bb.jpg` work too, so the image service resizes
  and transcodes on request.
- **A listing carries two icon images, and they differ on iPhone and iPad.**
  Inspected across 13 apps: iOS `artwork` is the raw full-bleed square, opaque,
  no corner mask; iOS `iconArtwork` is the same art masked to Apple's rounded
  square with transparent corners, as a device shows it. On Mac, `artwork` is
  already shaped with alpha and `iconArtwork` matches it, but `iconArtwork` is
  **absent** from some Mac listings (Slack for Desktop `803453959`, Spark
  Classic `1176895641`). `iconArtwork`'s token is `{w}x{h}{c}.{f}`, and filling
  it as `512x512bb.png` works. Each helper matches its own token exactly and
  refuses a template without it rather than returning it unfilled. Apple's
  documentation also shows an array form for `artwork`; not seen.
- **`cache-control: max-age=900, no-transform`.** Bursts of 200 requests at
  20/s and 400 at 36/s and 44/s (25 concurrent) all answered `200`, p50 0.48s,
  with no `429` and no latency growth. The limit is undocumented.
- **Not probed:** the `itvt` sToken cookie that exposes custom (B2B) apps.

### `POST /v2/mdm/commands` is routed again and authorizes per `commandType` (2026-10-22)

Withdrawn at v1872 and unrouted on 2026-09-14; published again at v2508 and
served. Probed on the EU gateway with controls in the same invocation
(`GET /pro/v2/mdm/commands?filter=active==true` 200; a bogus `/pro/v2/mdm/bogus`
repeated `403 BAD_PERMISSIONS`).

- **The gateway picks the privilege from the body.** `{}`, an unknown
  `commandType` and a body for a type the credential lacks all answer the
  unrouted-looking `403 BAD_PERMISSIONS`; a known type for a missing device
  answers the service's `404 NOT_FOUND "No managed device found for the
  supplied management id."` Credential A (no `recovery-lock:execute`): 403 for
  `SET_RECOVERY_LOCK`, 404 for every other type. Credential B: 404 for all 35.
  So the spec's four privileges are alternatives, not a conjunction.
- **Device lookup precedes field validation**: all 35 types answer 404 for a
  zero id, including those that need fields.
- **Real sandbox devices** (a Mac and an iPad, simulated): 19 types `201`
  on both; `ENABLE/DISABLE_REMOTE_DESKTOP` `201` on the Mac and
  `400 "…only supported for computers"` on the iPad; `ERASE_DEVICE` `201` on the
  iPad and `400 PIN cannot be null` on the Mac; `DEVICE_INFORMATION` and
  `DECLARATIVE_MANAGEMENT` `500 SYSTEM_EXCEPTION "Unable to perform MDM
  operation"` on both and on two tenant-scope computers, which looks like
  fixture behaviour; the rest `400` naming a missing field. A 201 body is
  `[{id, href}]`.
- **`GET /v2/mdm/commands` needs a filter** (`400` with empty `errors` without
  one — already pinned); with `uuid==<id>` it finds a queued command.
- **Reported, not a bug here:** `recovery-lock:execute` is enforced but absent
  from the published permissions map.

### Classic accounts: an API client may assign only the `Custom` privilege set (2026-10-27)

Probed with `curl` on three API-client credentials (two EU environments, one US),
each with a `GET /pro/v1/jamf-pro-version` 200 control in the same invocation.
Identical on all three.

| request | answer |
|---|---|
| `POST /proclassic/accounts/groupid/0`, `privilege_set` `Administrator` | `409` `Only an administrator can assign the ADMINISTRATOR privilege level` |
| same, `Auditor` | `409` `… the AUDITOR privilege level` |
| same, `Enrollment Only` | `409` `… the ENROLLMENT privilege level` |
| `POST /proclassic/accounts/userid/0`, `Administrator` or `Auditor` | `409`, same messages |
| same paths, `Custom` | `201` — the control: only the set differs |
| same paths, an unknown set (`Enrollment`, `Not A Set`) | `409` `Invalid privilege_set` — so `Enrollment Only` is the real name |
| `PUT /proclassic/accounts/groupid/{id}` moving a `Custom` group to `Administrator` or `Enrollment Only` | `403`, same messages |

- **Create is `409`, update is `403`.** The refusal is an authorization one; the
  create status is the odd one out.
- **The spec still lists all four values**, and the generated enum constants
  (`AccountPrivilegeSet…`, `GroupPrivilegeSet…`) keep offering them. The spec is
  followed; a consumer driving these endpoints from an API client can use only
  `Custom`.
- **Pro `POST /v1/accounts` does not behave this way yet.** The same credentials
  created accounts with `privilegeLevel` `ADMINISTRATOR`, `AUDITOR`, `CUSTOM` and
  `ENROLLMENT` (all `201`), and a `PUT` moving an `AUDITOR` account to
  `ADMINISTRATOR` was accepted. Expect that to change; nothing is pinned for it.
- **Not probed:** `PUT /proclassic/accounts/userid/{id}`, and whether a
  credential granted a different role changes any of this.
- Pinned by `TestAcceptance_Classic_AccountPrivilegeSetRefusedForAPIClient`. The
  CRUD and resolver tests for accounts and groups create with `Custom` for this
  reason.

### Classic in-house app upload: without `FORCE_IPA_UPLOAD` the IPA is never published (2026-12-16)

`POST /fileuploads/mobiledeviceapplicationsipa/id/{id}` declares no
`requestBody`; the server takes `multipart/form-data`, and the field name is
not significant (`name` and `file` both work). The part's filename becomes
`general.ipa.name` and is unique tenant-wide. Probed on one EU environment
credential, with a `GET /proclassic/mobiledeviceapplications` 200 control in
each invocation, and a 41 MB IPA.

| upload | answer | Classic record | cloud distribution point | console |
|---|---|---|---|---|
| empty body | `409` `API file upload exception:java.lang.NullPointerException` | — | — | — |
| to a nonexistent app id | `404` Classic status page; no app is created | — | — | — |
| multipart, no flag | `201` `<mobile_device_application><id>N</id>…` | `ipa.name` set, icon and version filled from the IPA | **no entry**, still absent after 30+ minutes and after a no-op PUT | "Availability pending", indefinitely |
| multipart, `?FORCE_IPA_UPLOAD=true` | `201`, same body | byte-identical to the row above | `MOBILE_DEVICE_APP` entry, `fileObjectId` = app id, `READY` within ~15 s | banner clears on reload |
| console upload, for comparison | form save | byte-identical to the rows above | `READY` within seconds | banner clears on reload |

Re-run on the same environment with the distribution point switched to
Amazon S3, then to none (`cdnType` `NONE`), a fresh app per upload:

| distribution point | with flag | without flag |
|---|---|---|
| Jamf Cloud | `201`; entry `READY` in ~15 s; banner clears | `201`; no entry; "Availability pending" indefinitely |
| Amazon S3 | `201`; entry `READY` in ~11 s; no banner | `201`; no entry; **no banner** |
| none | `201`; no entry (nothing to publish to); no banner | `201`; no entry; no banner |

So the upload succeeds either way, only the flag publishes the IPA, and only
Jamf Cloud turns the missing publish into a visible pending state. The spec's
"only supported for Jamf Cloud customers" is narrower than the wire: the flag
is accepted, and publishes, on S3 too, and is harmless with no distribution
point. Whether a device can install an S3 app uploaded without the flag was not
tested. The
spec does declare `FORCE_IPA_UPLOAD` ("Uploads the .ipa to Jamf Cloud
Distribution Service instead of the Jamf Pro database"); the operation's
whitelist entry simply never listed it. The flag works on an app record
created through the API moments before, as well as on one already holding an
upload.

**Readiness is not visible in the Classic record.** `ipa.uri` and `ipa.data`
are empty in every case above, and the console banner is rendered into the
page server-side with a Refresh action that only reloads it. The only API
signal is `GET /pro/v1/cloud-distribution-point/files`
(`ListCloudDistributionPointFilesV1`): the entry whose `type` is
`MOBILE_DEVICE_APP` and whose `fileObjectId` is the app id, with `status`
`READY` (`PENDING` and `ERROR` are the spec's other values; neither was
observed) — and only when a distribution point is configured.
`TestAcceptance_Classic_UploadFileMobileDeviceApplicationIPA` polls it, and
skips the poll under `cdnType` `NONE`.

**Deleting the app deletes its published file** (Jamf Cloud, 2026-12-16): a
fresh app uploaded with the flag had its inventory entry `READY` and its IPA in
`GET /pro/v1/jcds/files`; `DELETE /proclassic/mobiledeviceapplications/id/{id}`
answered `200` and both listings were empty within 5 s and still empty 95 s
later. Not tested on Amazon S3.

Switching the distribution point away from Jamf Cloud and back starts a new,
empty inventory (a new `inventoryId`): packages published before the switch no
longer appear in either listing.

The inventory lists one entry per **filename**: three console uploads of the
same `GoProjects.ipa` to three apps left a single entry, owned by the last
app. The earlier apps' files appear to have been displaced. Unverified beyond
that observation; give every upload a unique filename.

## Declarative Assets (`declarativeassets`, 2026-12-09)

The gateway mounts the API at `/declarative-assets` (`listen_path: /api/declarative-assets`); the spec's `servers` names `/declarative-asset-service`, which answers the plain-text `404 Not Found` of an unmounted namespace. Environment credential, repeated, with a blueprints control at 200:

- `GET /declarative-assets/v1/assets` → `200 {"results":[],"totalCount":0}`. `GET /v1/asset-payloads` → `403 BAD_PERMISSIONS`, correct: the route is POST-only.
- Creates answer `{id, href}`; an asset adds `declarationIdentifier`, equal to `id`.
- Service errors carry a numeric code: `404 [1017] Asset not found`, `404 [1003] Asset payload not found`, `409 [1004] Asset payload still in use` (deleting a payload an asset references).
- **The hosted route works end to end**: `InitiateHostedUpload` issues temporary credentials for bucket `us-east-1-prod-jcds2-file-objects`, path `tmp/{uuid}/`; a plain S3 `PutObject` at `path + fileName` succeeds, and `CreateAssetPayload` with `{fileName, contentType}` registers it. A fresh asset reads `fileStatus: "syncing"`. The credentials are write-only, so the object cannot be deleted by the caller. This route is the Declarative Assets service's own, not the deprecated Pro `InitiateJCDSUploadV1`.
- Pagination and the list `name` filter are exercised only on a one-row list; `ListAssets` uses `totalCount` pagination on the spec's `page`/`page-size` (max 100) and has not been probed with more than 100 assets.


### `SetDevicesGroupAssignmentV1` privilege moved to `devices:update` (2026-12-17)

v2709 changed the operation's `x-required-privileges` from `device-groups:update`
to `devices:update`. The authorization policy agrees on its `main` (2026-12-15,
the `group-assignment` allow block checks `devices:update`) and disagrees on the
checkout one commit older, which still names `device-groups:update`, so the
rule changed in the last days. **Wire evidence does not discriminate**: on an
EU environment credential `SetDevicesGroupAssignmentV1` for an unknown GUID
answers the routed `412 DEVICE_ASSIGNMENT_NOT_UPDATED` (the 412 is decided after
authorization), but that credential's grants are opaque, so it could hold either
privilege or both. Settling it needs a credential granted exactly one.
`devices:update` is in the published permissions map.

### Security Cloud device lookup by email is routed (2026-12-09)

`POST /securitycloud/v1/devices/lifecycle/search` (`SearchDevicesByEmailV1`),
published at v2580 and unrouted earlier on 2026-12-09, answers
`200 {"devices":[]}` for an email that matches no device, 2/2, on an EU
environment credential. A bogus path in the same namespace answered
`403 BAD_PERMISSIONS` in the same invocation, so the route is live rather than the
namespace being open. Pinned by `TestAcceptance_SecurityCloudDeviceLookupRouted`.
A lookup that matches a real device was not exercised.
