# "Image generation" module

Page `/imagegen` of the web admin (group System): AI image generation for the creation workshop (batches IG1, IG2, IG3 and IG6). An admin sends a text and reference images (illustrations of game units, uploaded images) to a paid provider; the images it draws come back as **candidates**, kept under the overlay. Code: `internal/imagegen` (provider, settings, jobs, worker, candidates, metrics) and `internal/webadmin/imagegen` (the pages); registered by `cmd/bfserver/web_imagegen.go`.

| | |
|---|---|
| Switch | `BF_IMAGEGEN=true` (default `false`: no page, no route, no worker, no metric) |
| Key file | `BF_IMAGEGEN_FAL_KEY_FILE` (optional, a Docker secret): when set, the key is read from it at each use and the key stored in the admin is not used |
| First provider | [fal.ai](https://fal.ai), behind the `imagegen.Provider` interface (others can be added: OpenAI, Google, ComfyUI) |
| Game | untouched: nothing the game reads changes, and the candidates are never served to it |

From a workshop draft, a job is bound to one of its slots (the artwork of a unit, its alternate artwork, the alternate artwork of a game unit): the form proposes the references, a chosen candidate can have its background removed, then goes into the draft fitted to the slot (§ "From a workshop draft", batches IG3 and IG6).

## What the page shows

- **State**: whether an API key is usable and where it comes from (the key file, or "stored in the database"; a stored key the key file overrides is said to be unused); the date of the last save of the settings.
- **This month**: the estimated spending of the month against the monthly cap (a gauge), what is left, and a note that the provider's own dashboard shows what was really billed. The month follows the server's time zone (`TZ`).
- **Models**: label, family, endpoint, price per image ("estimate" when it is not the price fal lists for that endpoint), enabled or not, the default one and the background removal one.
- **Latest jobs**, 20 per page (`?draft=<id>`: the jobs of one workshop draft, with a link back to it): job number, date and author, model (and "background removal", the draft and the slot when they apply), start of the text, estimated cost ("not counted" when it does not count toward the cap, below), state (`queued`, `running`, `done`, `failed`) and the thumbnails of its candidates.
- Warnings: no key, no overlay root (`BF_BALANCE_ROOT`), worker not running.

The links "Generate" (right `workshop.generate`) and "Settings" (owner) show only to those who may use them.

## Settings (`/imagegen/settings`, owner, sensitive mode)

The form opens and saves only in sensitive mode (password entered in the last 10 minutes). It carries the revision it was built from: a save over a newer revision is refused with 409. A save applies at once to the next jobs.

| Field | Values |
|---|---|
| fal.ai API key | write-only: the page says "Set" or "Not set", never the key; empty keeps it; "Remove the stored key" clears it. 8 to 512 printable characters without spaces (`id:secret` from the fal dashboard, Keys) |
| Models | up to 12 rows: id (lower-case letters, digits, hyphens; fixed once created), label, family, endpoint, price per image in USD (0 to 100), enabled; "Remove" deletes a row; the last, blank row adds one |
| Default model | an enabled generation model (one added by the same form included); the form opens on it |
| Background removal model | an enabled model of the `bria-rmbg` family, or "None" (the "Remove background" action is not offered); default `cutout` |
| Monthly cap (USD) | 0 to 10,000, default 20; 0 refuses every job |

A rejected form answers 422 with the fields marked; a key typed in it is not shown back.

**Models are settings, request schemas are code.** A model's family chooses the request body; its endpoint and price can be edited (a newer endpoint of the same family, a price that changed). The defaults, one model per family:

| Family | Default endpoint | Request (besides `prompt`, `image_urls`, `num_images`) | References | Images | Price per image |
|---|---|---|---|---|---|
| `nano-banana-pro` | `fal-ai/nano-banana-pro/edit` | `aspect_ratio` (10 ratios, default 5:4), `resolution` `1K`/`2K`/`4K` (default 2K) | 14 | 1–4 | $0.15, listed by fal; 4K counts twice |
| `gpt-image` | `openai/gpt-image-2.6/flare/edit` | `image_size` `{width, height}` (6 sizes, default 2048 × 1664), `quality: high`, `background` `opaque`/`transparent` | 16 | 1–4 | $0.25, an **estimate**: fal bills it per token-based unit, not per image |
| `flux-klein` | `blackforestlabs/flux-3/klein/edit-image` | `image_size` `{width, height}` (6 sizes, default 1600 × 1280) | 10 | 1–4 | $0.02, an estimate (fal bills it per megapixel) |
| `bria-rmbg` (background removal, model `cutout`) | `fal-ai/bria/background/remove` | only `image_url` (one image) and `sync_mode: true`; no `prompt` (fal bills it apart, $0.03), the answer is one `image` | 1 | 1 | $0.018, listed by fal |

The generation families send `output_format: png` and `sync_mode: true`. The `bria-rmbg` models are listed in the settings and the models table but never in the generation form's model choice. Only `gpt-image` draws a transparent background itself. At least one reference is always sent: text-only generation is out of scope.

### Key check

"Check the key" (owner, sensitive mode) asks fal, for free, whether it accepts the key and knows the endpoint of the default model (`GET https://api.fal.ai/v1/models?endpoint_id=<endpoint>`), then reads the prices fal lists for the enabled models' endpoints (`GET /v1/models/pricing?endpoint_id=…`, one request per endpoint), shown under each price field. Nothing is generated. The answer: accepted; accepted but endpoint unknown (404); or rejected (401/403, fal's message).

## Generate (`/imagegen/generate`, right `workshop.generate`)

The trial form: one job per submission.

- **Model** (a small GET form above, so that the fields follow the family without script), **text** (3 to 4,000 characters, in English), **images** (1 to 4), then per family the aspect ratio and the resolution, or the size in pixels, and "Transparent background" where the model draws one.
- **References**, at least one: game **unit ids** (at most 8; the server reads `unit/img/unit_ills_full_<id>.png` from the game files, and `…_<id>_2.png` too when "Also send their alternate art" is checked and the unit has one) and/or **uploaded images** (PNG or JPEG, at most 4 of 6 MiB). Each reference is reduced to 1,024 pixels and its transparent parts flattened on a dark background (RGB 38, 40, 52) before it is sent; the job records the SHA-256 of each original and its source (`unit:<id>`, `unit:<id>:2`, `upload:<name>`).
- **Estimated cost** of the job, shown before sending: price per image × images (× 2 at 4K for `nano-banana-pro`); the page script updates it as the fields change, and the month's spending against the cap shows next to it.

A job is refused, with the reason on the form (422), when a field is wrong (uploaded images must then be chosen again), when there is no key or no overlay root, when the worker is not running, when 16 jobs already wait, and when **the cap** would be exceeded: the estimates of the month's counted jobs plus this one must stay within it ("Refused: this job ($0.30) would take the month's spending to $1.20, over the cap of $1.00 ($0.90 already spent, estimates)."). Otherwise the job is written (`queued`) and the browser goes to its page.

## From a workshop draft (batches IG3 and IG6)

The files step of a unit draft (`/workshop/<id>#files`) has "Generate with AI" next to its artwork slot (`unit/img/unit_ills_full_<id>.png`, IG3), and next to its alternate artwork (`…_<id>_2.png`, AA4, IG6) once that is on; an alternate artwork draft of a game unit (kind `altart`, AA5, IG6) has it next to its `_2` artwork. The links show with `BF_IMAGEGEN=true` and the right `workshop.generate`, never on a published (frozen) file; "AI generations for this draft (N)" links to `/imagegen?draft=<id>` for every reader. The workshop module does not import this one: `cmd/bfserver/web_imagegen.go` gives it a small hook (`webworkshop.Generation`), and gives this module the workshop (`imagegenadmin.Drafts`, satisfied by `*workshop.Service`).

**The form** `/imagegen/generate?draft=<id>&slot=<path>` is the generation form bound to that slot:

- a header: draft number (link back), kind, unit id, name, element, template (or game unit), the target slot and its **reference size** (the canvas a used image is fitted to: the template's artwork for a unit's artwork; the draft's artwork, else the template's, for an AA4 alternate artwork; the game unit's artwork for kind `altart`; 1,300 × 1,100 when there is none);
- **proposed references**, checkboxes with thumbnails, all checked at first, at most 8, in this order: for an artwork, the draft's current file in the slot, the template's artwork, the artworks of the template's evolution line (`unit_evo_mst`); for an alternate artwork, the unit's own artwork (AA4: the draft's file, else the template's; AA5: `unit_ills_full_<id>.png`), the line's artworks, then any `_2` of the line. They come first ("image 1", "image 2"…), before the unit ids and uploads, which stay available. The server accepts only keys it proposes and reads them itself (the draft's pending file, or the game file);
- a **prompt skeleton** in English, from the pilot: the identity taken from the references ("the character shown in images 1 and 2"), never re-described (eyes, hair, face); a `Theme: THEME` line to replace with what the references do not show; full body inside the frame; the game's art style; "No text, no logo, no watermark, no frame, no scenery"; a plain light grey background to ease the cut-out (or a transparent one with `gpt-image`);
- defaults: the default model, the aspect ratio (or size) closest to the reference size (5:4 for 1,300 × 1,100), 2K.

The job keeps `draft_id`, `slot` (the target path) and its references' sources (`draft:<id>:<slot>`, `unit:<id>`, `unit:<id>:2`). A draft that no longer exists, a slot the draft does not have (a slot of another unit, a non-image slot), an alternate artwork that is off, or a published file is refused (422).

**Remove background**: on each candidate of a finished job that has no transparent background (right `workshop.generate`, its cost shown), "Remove background ($0.018)" sends a new job (`op` `cutout`): the background removal model, one image, no text, the candidate as its only reference at full resolution (a PNG up to 4,096 pixels is sent as is, a larger one reduced to 4,096; never to 1,024 like the references of a generation), the same draft and slot, `source_sha` the candidate. It is counted against the cap like any job. Its result is a candidate like the others (RGBA); a candidate that already has a transparent background (1 % of its pixels or more under alpha 16) shows "already transparent" and is not offered the removal (refused if sent: 422).

**Use in the draft**: on each candidate of a job bound to a draft (right `content.write`), "Use as artwork" or "Use as alternate artwork" (by the slot):

1. the PNG is decoded; without a transparent background it is refused unless "Use it with its background" is ticked;
2. its fully transparent margins (alpha under 8) are trimmed; it is scaled down only (Lanczos) to fit the slot's canvas, centred horizontally, its bottom on the canvas's bottom edge; the canvas has the reference size;
3. the PNG is deposited like an upload of that slot (`workshop.Service.Deposit`: same checks, 8 MiB, 4,096 pixels, frozen files), with the source `imagegen:<sha256 of the candidate>` (the draft page shows "generated with AI, candidate …"); what an upload of that slot redoes is redone: for an artwork the UN2 square, banner strip, portrait and thumbnail; for an alternate artwork the `_2` square, portrait, thumbnail and its five frames (batch 109, AA4/AA5). The portrait, thumbnail and `_2_100` files are never written directly;
4. back to the draft's files step with a notice; the file waits for the publication like any upload.

A job not bound to a draft has no "Use" button: its page says to start from the draft's page. A candidate of another job, a deleted one, a draft deleted since, a slot frozen since: refused (422).

## Jobs

- A background worker runs two jobs at a time; the others wait in a queue of 16. A call to the provider is bounded by 10 minutes.
- **Job page** `/imagegen/jobs/<id>`: state, error, candidates (thumbnail, full size, record, "already transparent", the actions of the previous section), request (operation: generation or background removal and its source image with the job that drew it; the workshop draft and slot, with a link back; dates, model, endpoint, parameters, estimated cost, text, references). While the job runs, a small script (`/imagegen/imagegen.js`, loaded by this page and the form only) asks `/imagegen/jobs/<id>/state` every 3 s, then less often, and reloads the page when the state changes; without script, a "Refresh" link.
- **Counted toward the cap**: every job, from its creation, except those that cannot have been billed: refused by fal with an HTTP error, or never sent (queued when the server stopped). A timeout, a network error after sending, or a server stop during the call are counted ("the provider may still bill it").
- At startup, the jobs a stopped server left end in error: `queued` ones as not billed, `running` ones as possibly billed.
- A job that fails while writing its images leaves none behind.

## Candidates

Kept through `internal/storage` (disk or bucket), under the overlay root:

```
<BF_BALANCE_ROOT>/workshop/generated/<sha256>.png        the image (fal's PNG byte for byte; a JPEG converted)
<BF_BALANCE_ROOT>/workshop/generated/<sha256>.thumb.png  its thumbnail (320 pixels)
<BF_BALANCE_ROOT>/workshop/generated/<sha256>.json       its record
```

The record: `sha256`, `job`, `op` (`generate` or `cutout`), `source` (a removal's source candidate), `provider`, `model`, `endpoint`, `family`, `prompt`, `references` (digest, source, bytes), `params`, `estimated_cost_micro_usd` (the job's estimate divided by its images), `created_at`, `width`, `height`, `transparent`, `draft_id` and `slot` (a job bound to a draft).

`workshop/` is the workshop's directory: the overlay neither lists nor publishes it, and the game serves only `content/`. The candidates go with the overlay into the backups. They are served to the admin only, by `/imagegen/files/<sha256>[.thumb].png` and `.json` (right `configuration`, `Cache-Control: no-store`, `X-Content-Type-Options: nosniff`).

"Delete all the images of the job" on a finished job (right `workshop.generate`; in its own row under the grid, with the number of images, apart from the cards: next to the first card it read as that image's button) removes its candidates; the job stays in the history, marked deleted.

## Privacy of the calls to fal

- `POST https://fal.run/<endpoint>` with `Authorization: Key <key>`, a JSON body, and the headers `X-Fal-Store-IO: 0` (fal keeps neither the request nor the answer) and `X-Fal-Object-Lifecycle-Preference: {"expiration_duration_seconds": 3600}` (any file fal still makes expires within an hour).
- References are sent inline as `data:image/png;base64,…` URIs; with `sync_mode: true` the images usually come back the same way. An `https` image address in the answer is fetched without the key; any other address is refused.
- fal errors (status, JSON `detail`, `error.message`, `message`) are shown as a sentence: "fal refused the request (HTTP 422): image_urls: Invalid image", "fal rejected the API key (HTTP 401): …".
- The key is never written to a page, the audit log, the server log, the metrics or the content export.

## Permissions

| Action | Viewer | Editor | Owner |
|---|---|---|---|
| See the page, the jobs and their images (`configuration`) | yes | yes | yes |
| Generate, remove a background, delete a job's images (`workshop.generate`) | no | yes | yes |
| Use a candidate in a workshop draft (`content.write`, the workshop's upload right) | no | yes | yes |
| Settings, key check (`imagegen`) | no | no | yes |

## Audit

| Code | Target | Content |
|---|---|---|
| `imagegen.settings.update` | `imagegen_settings` 1 | the columns that changed (`changed`); before and after values of the others; the key only by name (`fal_key` in `changed`), never its value |
| `workshop.imagegen.generate` | `imagegen_job` id | job, model, provider, endpoint, images, `estimated_cost_micro_usd`, parameters, the SHA-256 of the references, `draft` and `slot` (0 and empty: not bound) |
| `workshop.imagegen.cutout` | `imagegen_job` id | the removal job, `source_job`, `source` (the candidate's SHA-256), model, provider, endpoint, `estimated_cost_micro_usd`, `draft`, `slot` |
| `workshop.imagegen.use` | `file` `content/<slot>` | job, `candidate`, `draft`, `slot`, `sha256` of the fitted file, `canvas`, `image` (its size on it), `with_background`; the workshop writes its own `workshop.file.upload` in the same request |
| `workshop.imagegen.delete` | `imagegen_job` id | the SHA-256 of the deleted images |

## Metrics

Exported on `/metrics` with `BF_IMAGEGEN=true` and the web admin on (the worker lives with the module; absent otherwise); read from the database every 30 s and after each job.

| Metric | Labels | Value |
|---|---|---|
| `bf_imagegen_enabled` | | 1 |
| `bf_imagegen_jobs` | `model`, `state` | jobs |
| `bf_imagegen_estimated_cost_usd` | | estimated cost of all the counted jobs |
| `bf_imagegen_month_estimated_cost_usd` | | estimated cost of this month's counted jobs |
| `bf_imagegen_monthly_cap_usd` | | the monthly cap |

## Tables

Extension migration `20122026_ImageGen` (`internal/db/migration_imagegen.go`, SQLite dialect, translated for PostgreSQL; `internal/db/migration_imagegen_test.go` runs the statements of the package on both). Times are unix seconds, amounts micro-USD (1 USD = 1,000,000), text never NULL.

- **`imagegen_settings`**: one row, `id` 1, created by the migration: `fal_key`, `models` (JSON; empty: the default models), `default_model`, `cutout_model` (`cutout`; empty: none), `monthly_cap_micros` (20,000,000), `revision`, `updated_at`, `updated_by`.
- **`imagegen_jobs`** (index `imagegen_jobs_draft` on `draft_id, created_at`): `id`, `created_at`, `created_by`, `created_login`, `state`, `op` (`generate`, `cutout`), `draft_id` (0: none), `slot` (the target path), `source_sha` (a removal's source candidate), `model`, `provider`, `endpoint`, `family`, `prompt`, `params` (JSON), `refs` (JSON), `images`, `cost_micros`, `counted` (0/1), `results` (JSON list of SHA-256), `error` (an encoded message), `started_at`, `finished_at`, `deleted_at`, `deleted_by`.

The content export classifies `imagegen_settings` with the admin accounts (`user`: it holds the key) and `imagegen_jobs` as a log (`journal`): neither is exported.

## Tests

- `internal/imagegen`: a fake fal (`httptest`, TLS) checks method, path, the key and the two privacy headers, the body of each family, data URIs and https results (fetched without the key), error bodies, timeouts, the key check and the listed prices; the settings (key write-only, revision, validation); the jobs end to end with a fake provider (references reduced and flattened, candidates and records written under `workshop/generated`, never under `content/`), the cap and the month, the restart recovery, the key file, the metrics.
- `internal/webadmin/imagegen`: rights of each role, sensitive mode, 409, key never in a page or the audit log, the trial form (multipart) to the job page and its images (`no-store`), refusals, deletion, French; with a fake workshop (`draft_test.go`): the draft-bound form (header, proposed references, skeleton, ratio and 2K), the job's draft and references, the draft's job list, refusals; "Remove background" (job, source, cap, transparent result, no model) and "Use as artwork" (opaque refusal and "with its background", audit, redirect, unbound job, deleted draft, rights).
- `internal/imagegen` (`cutout_test.go`): the `bria-rmbg` body and answer on the fake fal; `SubmitCutout` (draft and slot inherited, full-size source, record, cap, refusals).
- `internal/workshop` (`generation_test.go`): the fit (trim, scale down only, bottom-centre, opaque refusal, empty image); the targets and proposed references of a unit draft (artwork, AA4 alternate artwork) and of kind `altart`; "use" into the artwork slot (UN2 files redone) and into the `_2` slot (AA4 and AA5: square, portrait, thumbnail and frames redone); refusals (alternate artwork off, frozen, other kinds).
- `internal/webadmin/workshop` (`generation_test.go`): the links of the draft page only with the hook (editor and owner: generate; reader: the jobs), the AI source of a file, French.
- `cmd/bfserver`: the admin crawl runs with `BF_IMAGEGEN=true`; with the switch off the factory returns no module.
- No test, and no check by hand, calls the real fal to generate: it bills each image.
