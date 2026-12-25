# "Image generation" module

Page `/imagegen` of the web admin (group System): AI image generation for the creation workshop (batches IG1, IG2, IG3, IG5, IG6 and IG7). An admin sends a text and reference images (illustrations of game units, uploaded images) to a paid provider, or to an image server of their own (ComfyUI, a server of the OpenAI images API such as vLLM-Omni); the images it draws come back as **candidates**, kept under the overlay. Code: `internal/imagegen` (provider, settings, jobs, worker, candidates, metrics) and `internal/webadmin/imagegen` (the pages); registered by `cmd/bfserver/web_imagegen.go`.

| | |
|---|---|
| Switch | `BF_IMAGEGEN=true` (default `false`: no page, no route, no worker, no metric) |
| Key file | `BF_IMAGEGEN_FAL_KEY_FILE` (optional, a Docker secret): when set, the key is read from it at each use and the key stored in the admin is not used |
| Providers | [fal.ai](https://fal.ai) (paid), and the operator's own image servers (§ "Local servers"): ComfyUI and the OpenAI-compatible images API, all behind the `imagegen.Provider` interface |
| Game | untouched: nothing the game reads changes, and the candidates are never served to it |

From a workshop draft, a job is bound to one of its slots (the artwork of a unit, its alternate artwork, the alternate artwork of a game unit): the form proposes the references, a chosen candidate can have its background removed, then goes into the draft fitted to the slot (§ "From a workshop draft", batches IG3 and IG6). The battle animation of a unit is drawn the same way, as pose sheets the workshop cuts out and plays (§ "Pose sheets", batch IG7).

The pages follow the common frame of the admin (title, sentence and guide in the header band). A unit's step "Pictures"
([workshop.md](workshop.md) § "The journey of a unit") offers "Generate with AI" on each artwork slot.

## What the page shows

- **State**: whether an API key is usable and where it comes from (the key file, or "stored in the database"; a stored key the key file overrides is said to be unused); the local servers (label, kind, address, enabled or not); the date of the last save of the settings.
- **This month**: the estimated spending of the month against the monthly cap (a gauge), what is left, and a note that the provider's own dashboard shows what was really billed. The month follows the server's time zone (`TZ`).
- **Models**: label, family, server ("fal.ai" or a local server's label, "server off" when it is disabled or gone), endpoint, price per image ("estimate" when it is not the price fal lists for that endpoint, "free" for a local model at $0), enabled or not, the default one and the background removal one.
- **Latest jobs**, 20 per page (`?draft=<id>`: the jobs of one workshop draft, with a link back to it): job number, date and author, model (and "background removal", the draft and the slot when they apply), start of the text, estimated cost ("not counted" when it does not count toward the cap, below), state (`queued`, `running`, `done`, `failed`) and the thumbnails of its candidates.
- **Nothing can be drawn yet** (no key while a fal.ai model is enabled): the two ways to set it up, an account at fal.ai or a server of your own, with the button to the settings for an owner and "an owner sets it in the settings" for the others. While neither exists, that button is the gold one, not "Generate". The form says the same in one line, with a link here.
- Warnings: a key file that cannot be read, no overlay root (`BF_BALANCE_ROOT`), worker not running.

The links "Generate" (right `workshop.generate`), "Settings" and "ComfyUI workflows" (owner) show only to those who may use them.

## Settings (`/imagegen/settings`, owner, sensitive mode)

The form opens and saves only in sensitive mode (password entered in the last 10 minutes). It carries the revision it was built from: a save over a newer revision is refused with 409. A save applies at once to the next jobs.

| Field | Values |
|---|---|
| fal.ai API key | write-only: the page says "Set" or "Not set", never the key; empty keeps it; "Remove the stored key" clears it. 8 to 512 printable characters without spaces (`id:secret` from the fal dashboard, Keys) |
| Local servers | up to 6 rows: id, label, kind (ComfyUI or OpenAI-compatible images API), address, token (write-only), time limit, enabled; "Remove" deletes a row; the last, blank row adds one (§ "Local servers") |
| Models | up to 12 rows: id (lower-case letters, digits, hyphens; fixed once created), label, family, server ("fal.ai" or a local server of the family's kind), endpoint, price per image in USD (0 to 100; empty for a local model: 0), enabled; "Remove" deletes a row; the last, blank row adds one |
| Default model | an enabled generation model (one added by the same form included); the form opens on it |
| Background removal model | an enabled model of the `bria-rmbg` or `comfyui-cutout` family, or "None" (the "Remove background" action is not offered); default `cutout` |
| Monthly cap (USD) | 0 to 10,000, default 20; 0 refuses every paid job; a free job (a local model at $0) is never refused |

A rejected form answers 422 with the fields marked; a key or a token typed in it is not shown back.

**Models are settings, request schemas are code.** A model's family chooses the request body; its endpoint and price can be edited (a newer endpoint of the same family, a price that changed). The defaults, one model per family:

| Family | Default endpoint | Request (besides `prompt`, `image_urls`, `num_images`) | References | Images | Price per image |
|---|---|---|---|---|---|
| `nano-banana-pro` | `fal-ai/nano-banana-pro/edit` | `aspect_ratio` (10 ratios, default 5:4), `resolution` `1K`/`2K`/`4K` (default 2K) | 14 | 1–4 | $0.15, listed by fal; 4K counts twice |
| `gpt-image` | `openai/gpt-image-2.6/flare/edit` | `image_size` `{width, height}` (9 sizes, default 2048 × 1664), `quality: high`, `background` `opaque`/`transparent`, `reasoning_effort: high` for a pose sheet only | 16 | 1–4 | $0.10, an **estimate**: fal bills it per token-based unit, not per image ($0.05 to $0.09 measured on 2026-12-25) |
| `flux-klein` | `blackforestlabs/flux-3/klein/edit-image` | `image_size` `{width, height}` (6 sizes, default 1600 × 1280) | 10 | 1–4 | $0.02, an estimate (fal bills it per megapixel) |
| `bria-rmbg` (background removal, model `cutout`) | `fal-ai/bria/background/remove` | only `image_url` (one image) and `sync_mode: true`; no `prompt` (fal bills it apart, $0.03), the answer is one `image` | 1 | 1 | $0.018, listed by fal |

The generation families send `output_format: png` and `sync_mode: true`. The background removal models (`bria-rmbg`, `comfyui-cutout`) are listed in the settings and the models table but never in the generation form's model choice. Only `gpt-image` draws a transparent background itself. A fal.ai job always sends at least one reference; a local model may draw from the text alone (§ "Local servers").

### Providers check

"Check the providers" (owner, sensitive mode) checks, for free and without generating anything, each provider the enabled models use; the results show at the top of the settings page, one line each:

- **fal.ai**, while a fal.ai model is enabled: whether fal accepts the key and knows the endpoint of the default fal.ai model (`GET https://api.fal.ai/v1/models?endpoint_id=<endpoint>`), then the prices fal lists for the enabled models' endpoints (`GET /v1/models/pricing?endpoint_id=…`, one request per endpoint), shown under each price field. The answer: accepted; accepted but endpoint unknown (404); rejected (401/403, fal's message); or "No API key".
- **each enabled local server**, at the same time, within 20 s: a ComfyUI answers `GET /system_stats` (its version is shown; nothing about its machine), then `GET /object_info/<class_type>` for each node type of the workflows of its enabled models (`{}`: a node type it does not know, a custom node to install); an OpenAI-compatible server answers `GET /v1/models` (the models it serves; the enabled models whose endpoint it does not serve are named). An unreachable server, a rejected token or a redirect is said as such.

## Local servers (ComfyUI, OpenAI-compatible; batch IG5)

Image servers on the operator's own machines: nothing is billed, and the references never leave the operator's network. A model of the settings runs on one of them when its **server** column names it; the family must be of the server's kind.

| Kind | Server | Families | Endpoint of a model |
|---|---|---|---|
| `comfyui` | [ComfyUI](https://github.com/comfyanonymous/ComfyUI) | `comfyui` (generation: runs a stored workflow), `comfyui-cutout` (background removal: runs a stored background removal workflow; 1 reference, 1 image) | the id of a stored workflow that does what the family does |
| `openai` | a server of the OpenAI images API: vLLM-Omni today | `openai-edit` (from references, `POST /v1/images/edits`; 1 to 4 references), `openai-generate` (from the text alone, `POST /v1/images/generations`; no reference) | the name of the model the server serves (`Qwen/Qwen-Image-Edit-2511`; no spaces) |

**A server**: id (lower-case letters, digits, hyphens), label, kind, **address**, **token**, **time limit** (1 to 60 minutes, default 10: it bounds a whole job on that server), enabled. At most 6.

- The address is the base one: `http://` or `https://`, a host (a LAN address is fine), maybe a port and a path (behind a reverse proxy); no user, query or fragment. A trailing `/` is removed, and a trailing `/v1` for an OpenAI-compatible server (the server adds it).
- The token is optional and write-only like the fal key (the page says "Set" or "Not set"; empty keeps it; "Remove the stored token" clears it; never in a page, a log or the audit log, which records `bearer_set` only). A stored token never follows the server to another scheme, host or port: when one of them changes and the token field is empty, the form is refused ("The address changed: type the token again, or tick Remove the stored token."); a new path keeps it. It is sent as `Authorization: Bearer <token>`. ComfyUI has no authentication of its own: keep it on a trusted network (`--listen` only there), or put it behind a reverse proxy that checks this token. vLLM checks it itself with `--api-key`.
- The calls go from the game server to that address: only owners set it, in sensitive mode. They go direct, never through a proxy of the environment (`HTTP_PROXY`, `HTTPS_PROXY`). A redirect is not followed (it is an error: check the address); the answers are bounded (4 MiB of JSON, 48 MiB per ComfyUI image, 128 MiB for an OpenAI-compatible answer, its images in base64).
- A disabled or removed server keeps its models in the settings, but their jobs are refused, and a job already queued for it ends in error, "not sent".

**Models on a local server** are free: their price is 0 unless the owner sets an estimate (then they count toward the cap like a paid job). Their sizes, in pixels: 1024 × 1024, 1280 × 1024 (default), 1024 × 1280, 1152 × 896, 896 × 1152, 1344 × 768, 768 × 1344, 1536 × 1536, 1600 × 1280, 1280 × 1600; 1 to 4 images per job. A failed local job is never counted toward the cap.

### ComfyUI

**Workflows** (`/imagegen/workflows`, owner, sensitive mode): up to 20, each at most 1 MiB, in ComfyUI's **API format** (in ComfyUI: File › Export (API); the editor format, with `nodes` and `links`, is refused and says so). The list shows id, label, operation (generation or background removal), the references it takes, its placeholders ("no {{seed}}: one image per job" for a generation workflow without it), its size and the models that use it; a workflow's page shows its node types, offers its JSON as a download, replaces it (a new file or text; empty: only the label changes) and deletes it, which is refused while a model uses it. Its operation cannot change while a model uses it either. Each change is audited (§ "Audit"); the jobs use the new version at once.

Mark in the workflow, in the inputs of its nodes, what the server fills in:

| Placeholder | Becomes | Rule |
|---|---|---|
| `{{prompt}}` | the job's text | the whole value of a text input, or part of it (`"masterpiece, {{prompt}}"`); required in a generation workflow, refused in a background removal one |
| `{{seed}}` | a random seed below 2^48, new for each run | the whole value of an input; becomes a number. Without it, a generation workflow gives one image per job: ComfyUI would answer the same graph again with the same image |
| `{{width}}`, `{{height}}` | the size chosen in the form | the whole values of inputs, both or neither (neither: the workflow's own size, and the form asks none); numbers |
| `{{image1}}` … `{{image8}}` | the name ComfyUI gave to an uploaded reference (the `image` input of a `LoadImage` node) | the whole value of an input; numbered from 1 without a gap; a background removal workflow has `{{image1}}` only |

A generation workflow with `{{image1}}` to `{{imageN}}` takes 1 to N references (with fewer, the last one fills the other inputs); one without image placeholder draws from the text alone. Any other `{{…}}` is refused.

**A job** of N images is N runs of the workflow, one after the other, each with its own seed:

1. each reference is uploaded once: `POST /upload/image` (multipart `image`, named `bf-<16 hex of its SHA-256>.png`, `overwrite=true`, `type=input`);
2. `POST /prompt {"prompt": <the filled workflow>, "client_id": "bfserver", "prompt_id": <a new UUID>}`; a refused workflow (HTTP 400: a model file it lacks, a node it does not know) ends the job with ComfyUI's message and its first node error ("ComfyUI refused the workflow (HTTP 400): … — CheckpointLoaderSimple (node 4): Value not in list: ckpt_name: …");
3. `GET /history/<prompt_id>` every second until the run is there; up to 5 failed reads in a row (no answer, an HTTP 5xx of ComfyUI or of a proxy) are waited out, the sixth ends the job; a failed run ends the job with the node and the exception ComfyUI reports;
4. its images of type `output` (else `temp`), node by node in the order of their ids, up to 8 per run, by `GET /view?filename=…&subfolder=…&type=…`. A workflow that returns no image (no `SaveImage` or `PreviewImage` node) is an error.

When a run ends in error once queued (the job's time limit, the game server stopping, the reads failing, the run failing), it is dropped from ComfyUI's queue, and stopped only if it is the one running, as far as it goes (5 s at most): `POST /queue {"delete": [<prompt_id>]}`, then `GET /queue`, then `POST /interrupt {"prompt_id"}` only when `queue_running` holds that id. An older ComfyUI ignores the `prompt_id` of `/interrupt` and stops whatever runs, a render of the operator's own maybe: hence the check. After a timeout the job says "the image server may still be drawing it".

A stored workflow that no longer passes these rules (after an upgrade, say) is not run: its page says so, the list marks it "unusable", and its models are refused as if it were missing. Replace it.

**What stays on the ComfyUI machine**: the uploaded references in its `input/` directory and the images it drew in `output/` (or `temp/`). The game server never deletes them: clean them there.

**Examples** with core nodes only, to adapt (the checkpoint `sd_xl_base_1.0.safetensors` is the operator's to change): [`examples/comfyui-sdxl-txt2img.json`](examples/comfyui-sdxl-txt2img.json) (`{{prompt}}`, `{{seed}}`, `{{width}}`, `{{height}}`: from the text alone) and [`examples/comfyui-sdxl-img2img.json`](examples/comfyui-sdxl-img2img.json) (`{{image1}}` scaled to the size, encoded, then redrawn with a denoise of 0.6).

### OpenAI-compatible images API

- **vLLM-Omni**: `vllm serve <model> --omni [--port 8091] [--api-key <token>]`, one model per server (an edit model such as `Qwen/Qwen-Image-Edit-2511` for `openai-edit`, a text-to-image model for `openai-generate`). Address `http://<host>:8091`.
- `openai-generate`: `POST /v1/images/generations` with JSON `{"model", "prompt", "n", "size": "<w>x<h>", "response_format": "b64_json", "seed"}`.
- `openai-edit`: `POST /v1/images/edits`, multipart: `model`, `prompt`, one `image` part per reference (`ref-1.png`, `ref-2.png`…), `n`, `size`, `response_format=b64_json`, `output_format=png`, `seed`.
- Only `data[].b64_json` is read; an answer with image addresses only is an error (addresses are not fetched). `seed` (random) is an extension of vLLM-Omni; a server that ignores it still draws. Errors (`error.message`, `detail`, `message`) are shown as a sentence: "The image server refused the request (HTTP 404): …", "The image server rejected the token (HTTP 401): …".
- **Ollama**: not yet. Its server refuses image models through its API ("image generation models are not currently supported"); its image generation is experimental, from its command line only, on macOS. When Ollama, LocalAI or another server answers `POST /v1/images/generations` or `/v1/images/edits` with `b64_json`, it is added as an OpenAI-compatible server, without code.

## Generate (`/imagegen/generate`, right `workshop.generate`)

The trial form: one job per submission.

- **Model** (a small GET form above, so that the fields follow the family without script), **text** (3 to 4,000 characters, in English), **images** (1 to 4), then per family the aspect ratio and the resolution, or the size in pixels, and "Transparent background" where the model draws one.
- **References**, as the model takes them (at least one for a fal.ai model; for a local model, the hint says how many: none for a text-only model, from 1 to N for a ComfyUI workflow with N image inputs): game **unit ids** (at most 8; the server reads `unit/img/unit_ills_full_<id>.png` from the game files, and `…_<id>_2.png` too when "Also send their alternate art" is checked and the unit has one) and/or **uploaded images** (PNG or JPEG, at most 4 of 6 MiB). Each reference is reduced to 1,024 pixels and its transparent parts flattened on a dark background (RGB 38, 40, 52) before it is sent; the job records the SHA-256 of each original and its source (`unit:<id>`, `unit:<id>:2`, `upload:<name>`).
- **Estimated cost** of the job, shown before sending: price per image × images (× 2 at 4K for `nano-banana-pro`); the page script updates it as the fields change, and the month's spending against the cap shows next to it. A local model at $0 says "Free" and the server it runs on.

A job is refused, with the reason on the form (422), when a field is wrong (uploaded images must then be chosen again), when there is no key (a fal.ai model) or no overlay root, when the model's local server is disabled or gone, when the worker is not running, when 16 jobs already wait, and when **the cap** would be exceeded: the estimates of the month's counted jobs plus this one must stay within it ("Refused: this job ($0.30) would take the month's spending to $1.20, over the cap of $1.00 ($0.90 already spent, estimates)."). Otherwise the job is written (`queued`) and the browser goes to its page.

## From a workshop draft (batches IG3 and IG6)

The files step of a unit draft (`/workshop/<id>#files`) has "Generate with AI" next to its artwork slot (`unit/img/unit_ills_full_<id>.png`, IG3), and next to its alternate artwork (`…_<id>_2.png`, AA4, IG6) once that is on; an alternate artwork draft of a game unit (kind `altart`, AA5, IG6) has it next to its `_2` artwork. The links show with `BF_IMAGEGEN=true` and the right `workshop.generate`, never on a published (frozen) file; "AI generations for this draft (N)" links to `/imagegen?draft=<id>` for every reader. The workshop module does not import this one: `cmd/bfserver/web_imagegen.go` gives it a small hook (`webworkshop.Generation`), and gives this module the workshop (`imagegenadmin.Drafts`, satisfied by `*workshop.Service`).

**The form** `/imagegen/generate?draft=<id>&slot=<path>` is the generation form bound to that slot:

- a header: draft number (link back), kind, unit id, name, element, template (or game unit), the target slot and its **reference size** (the canvas a used image is fitted to: the template's artwork for a unit's artwork; the draft's artwork, else the template's, for an AA4 alternate artwork; the game unit's artwork for kind `altart`; 1,300 × 1,100 when there is none);
- **proposed references**, checkboxes with thumbnails, all checked at first, at most 8, in this order: for an artwork, the draft's current file in the slot, the template's artwork, the artworks of the template's evolution line (`unit_evo_mst`); for an alternate artwork, the unit's own artwork (AA4: the draft's file, else the template's; AA5: `unit_ills_full_<id>.png`), the line's artworks, then any `_2` of the line. They come first ("image 1", "image 2"…), before the unit ids and uploads, which stay available. The server accepts only keys it proposes and reads them itself (the draft's pending file, or the game file);
- a **prompt skeleton** in English, from the pilot: the identity taken from the references ("the character shown in images 1 and 2"), never re-described (eyes, hair, face); a `Theme: THEME` line to replace with what the references do not show; full body inside the frame; the game's art style; "No text, no logo, no watermark, no frame, no scenery"; a plain light grey background to ease the cut-out (or a transparent one with `gpt-image`);
- defaults: the default model, the aspect ratio (or size) closest to the reference size (5:4 for 1,300 × 1,100), 2K.

The job keeps `draft_id`, `slot` (the target path) and its references' sources (`draft:<id>:<slot>`, `unit:<id>`, `unit:<id>:2`). A draft that no longer exists, a slot the draft does not have (a slot of another unit, a non-image slot), an alternate artwork that is off, or a published file is refused (422).

**Remove background**: on each candidate of a finished job that has no transparent background (right `workshop.generate`, its cost shown), "Remove background ($0.018)" ("Remove background (free)" with a free local model) sends a new job (`op` `cutout`): the background removal model, one image, no text, the candidate as its only reference at full resolution (a PNG up to 4,096 pixels is sent as is, a larger one reduced to 4,096; never to 1,024 like the references of a generation), the same draft and slot, `source_sha` the candidate. It is counted against the cap like any job. Its result is a candidate like the others (RGBA); a candidate that already has a transparent background (1 % of its pixels or more under alpha 16) shows "already transparent" and is not offered the removal (refused if sent: 422).

**Use in the draft**: on each candidate of a job bound to a draft (right `content.write`), "Use as artwork" or "Use as alternate artwork" (by the slot):

1. the PNG is decoded; without a transparent background it is refused unless "Use it with its background" is ticked;
2. its fully transparent margins (alpha under 8) are trimmed; it is scaled down only (Lanczos) to fit the slot's canvas, centred horizontally, its bottom on the canvas's bottom edge; the canvas has the reference size;
3. the PNG is deposited like an upload of that slot (`workshop.Service.Deposit`: same checks, 8 MiB, 4,096 pixels, frozen files), with the source `imagegen:<sha256 of the candidate>` (the draft page shows "generated with AI, candidate …"); what an upload of that slot redoes is redone: for an artwork the UN2 square, banner strip, portrait and thumbnail; for an alternate artwork the `_2` square, portrait, thumbnail and its five frames (batch 109, AA4/AA5). The portrait, thumbnail and `_2_100` files are never written directly;
4. back to the draft's files step with a notice; the file waits for the publication like any upload.

A job not bound to a draft has no "Use" button: its page says to start from the draft's page. A candidate of another job, a deleted one, a draft deleted since, a slot frozen since: refused (422).

## Pose sheets (batch IG7)

The battle animation of a unit draft is made from two or three sheets ([workshop.md](workshop.md) § "IG7"); "Draw with AI" next to each one opens the generation form bound to the slot `poses/idle`, `poses/attack` or `poses/effects` (paths of their own, no game file has them). What changes from an artwork (`internal/webadmin/imagegen/poses.go`):

- **the references** (`workshop.Service.GenerationReferences`):

  | Sheet | Image 1 | Then |
  |---|---|---|
  | idle | the unit's artwork (the draft's, else the template's) | the style sheet |
  | attack | the unit's own sprite: its resting pose and a run pose, cut from the kept idle sheet (**required**: the form is refused without it) | the style sheet |
  | effects | the unit's artwork | |

  The **style sheet** is made by the server from the game files (nothing in git): three game units, each at rest, running and attacking, without their effects, enlarged without blur; slender ones or massive ones after the **build** saved in the draft (on foot, or mounted and massive), never the template's own evolution line; those the game files lack are skipped. References made by the server are sent up to 2,048 pixels instead of 1,024 (`Given.Whole`): their pixels must stay sharp;
- **the text** is complete, ready to send: the grid, one pose per cell in the order the workshop plays them (they follow the **kind of attack** saved in the draft: weapon strike, shot, spell), one scale and one ground line, the style of a small battle sprite of the unit's build, at its height; for the effects, the matter of the unit's element on flat black. **Describe the weapon** at the end of the "Weapon" line when the artwork does not show it well: a small one, or one lost among chains and ornaments, is otherwise replaced by something else of the artwork (seen on 860758: a chain with spikes instead of her wand; right at once with ten words about it);
- **defaults**: the default model when it draws a transparent background itself or runs on a local server, otherwise the first enabled model that does (`gpt-image`); 2048 × 1360 (idle), 2304 × 1280 (attack), 2048 × 1024 (effects), or the closest the model offers; a transparent background when the model draws one, except for the effects; `reasoning_effort: high` with `gpt-image`. The pilots were drawn with `gpt-image`; the other models are allowed, a plain background to remove then being asked for;
- **"Use as idle sheet"** (`attack`, `effects`): the candidate is checked and kept in the draft as an uploaded sheet would be, not fitted to anything; a sheet whose poses cannot be told apart is refused with their number. "Remove background" is offered on the idle and attack sheets, never on the effects. Back to the draft, which says whether the animation was made.

Order: idle, check it in the draft, then attack and effects. A full set costs $0.15 to $0.30 with `gpt-image`, one image per sheet.

## Jobs

- A background worker runs two jobs at a time; the others wait in a queue of 16. A call to fal is bounded by 10 minutes; a job on a local server by that server's time limit.
- **Job page** `/imagegen/jobs/<id>`: state, error, candidates (thumbnail, full size, record, "already transparent", the actions of the previous section), request (operation: generation or background removal and its source image with the job that drew it; the workshop draft and slot, with a link back; dates, model, endpoint, parameters, estimated cost, text, references). While the job runs, a small script (`/imagegen/imagegen.js`, loaded by this page and the form only) asks `/imagegen/jobs/<id>/state` every 3 s, then less often, and reloads the page when the state changes; without script, a "Refresh" link.
- **Counted toward the cap**: every job, from its creation, except those that cannot have been billed: refused by fal with an HTTP error, or never sent (queued when the server stopped). A timeout, a network error after sending, or a server stop during the call are counted ("the provider may still bill it"). A job on a local server costs its estimate (usually 0) and a failed one is never counted.
- At startup, the jobs a stopped server left end in error: `queued` ones as not billed, `running` ones as possibly billed (on a local server: not counted, "the image server may still be drawing it").
- A job that fails while writing its images leaves none behind.
- A bug in a job (a provider's code that panics) ends that job in error, not counted ("The job stopped on an internal error: …", with the stack in the log); the server and the worker go on.
- The estimated cost of a free job (a local model at $0) shows "free", without "not counted".

## Candidates

Kept through `internal/storage` (disk or bucket), under the overlay root:

```
<BF_BALANCE_ROOT>/workshop/generated/<sha256>.png        the image (fal's PNG byte for byte; a JPEG converted)
<BF_BALANCE_ROOT>/workshop/generated/<sha256>.thumb.png  its thumbnail (320 pixels)
<BF_BALANCE_ROOT>/workshop/generated/<sha256>.json       its record
```

The record: `sha256`, `job`, `op` (`generate` or `cutout`), `source` (a removal's source candidate), `provider`, `server` (a local server's id), `model`, `endpoint`, `family`, `prompt`, `references` (digest, source, bytes), `params`, `estimated_cost_micro_usd` (the job's estimate divided by its images), `created_at`, `width`, `height`, `transparent`, `draft_id` and `slot` (a job bound to a draft).

`workshop/` is the workshop's directory: the overlay neither lists nor publishes it, and the game serves only `content/`. The candidates go with the overlay into the backups. They are served to the admin only, by `/imagegen/files/<sha256>[.thumb].png` and `.json` (right `configuration`, `Cache-Control: no-store`, `X-Content-Type-Options: nosniff`).

"Delete all the images of the job" on a finished job (right `workshop.generate`; in its own row under the grid, with the number of images, apart from the cards: next to the first card it read as that image's button) removes its candidates; the job stays in the history, marked deleted.

## Privacy of the calls to fal

- `POST https://fal.run/<endpoint>` with `Authorization: Key <key>`, a JSON body, and the headers `X-Fal-Store-IO: 0` (fal keeps neither the request nor the answer) and `X-Fal-Object-Lifecycle-Preference: {"expiration_duration_seconds": 3600}` (any file fal still makes expires within an hour).
- References are sent inline as `data:image/png;base64,…` URIs; with `sync_mode: true` the images usually come back the same way. An `https` image address in the answer is fetched without the key; any other address is refused.
- fal errors (status, JSON `detail`, `error.message`, `message`) are shown as a sentence: "fal refused the request (HTTP 422): image_urls: Invalid image", "fal rejected the API key (HTTP 401): …".
- The key is never written to a page, the audit log, the server log, the metrics or the content export.

The calls to a local server (§ "Local servers") stay on the operator's network; its token follows the same rules as the key.

## Permissions

| Action | Viewer | Editor | Owner |
|---|---|---|---|
| See the page, the jobs and their images (`configuration`) | yes | yes | yes |
| Generate, remove a background, delete a job's images (`workshop.generate`) | no | yes | yes |
| Use a candidate in a workshop draft (`content.write`, the workshop's upload right) | no | yes | yes |
| Settings, providers check, ComfyUI workflows (`imagegen`) | no | no | yes |

## Audit

| Code | Target | Content |
|---|---|---|
| `imagegen.settings.update` | `imagegen_settings` 1 | the columns that changed (`changed`); before and after values of the others; the key only by name (`fal_key` in `changed`), never its value; the local servers with `bearer_set` instead of their token |
| `imagegen.workflow.create`, `.update`, `.delete` | `imagegen_workflow` id | label, operation, references, placeholders, bytes and the SHA-256 of its JSON (before and after for a replacement), never the JSON |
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

- **`imagegen_settings`**: one row, `id` 1, created by the migration: `fal_key`, `models` (JSON; empty: the default models; a local model has its `server`), `default_model`, `cutout_model` (`cutout`; empty: none), `monthly_cap_micros` (20,000,000), `servers` (JSON list of the local servers, their tokens included; `20122026_ImageGenLocal`), `revision`, `updated_at`, `updated_by`.
- **`imagegen_jobs`** (index `imagegen_jobs_draft` on `draft_id, created_at`): `id`, `created_at`, `created_by`, `created_login`, `state`, `op` (`generate`, `cutout`), `draft_id` (0: none), `slot` (the target path), `source_sha` (a removal's source candidate), `model`, `provider`, `server` (the local server's id, empty for fal; `20122026_ImageGenLocal`), `endpoint`, `family`, `prompt`, `params` (JSON), `refs` (JSON), `images`, `cost_micros`, `counted` (0/1), `results` (JSON list of SHA-256), `error` (an encoded message), `started_at`, `finished_at`, `deleted_at`, `deleted_by`.

- **`imagegen_workflows`** (`20122026_ImageGenLocal`): `id` (primary key), `label`, `op`, `workflow` (the JSON as uploaded), `created_at`, `updated_at`, `updated_by`.

The extension migration `20122026_ImageGenLocal` adds the two columns (each only when missing, so that a retry passes) and the workflows table. The content export classifies `imagegen_settings` (it holds the key and the tokens) and `imagegen_workflows` (this server's configuration) with the admin accounts (`user`), and `imagegen_jobs` as a log (`journal`): none is exported.

## Tests

`TestNothingSetUp` (`internal/webadmin/imagegen/nodata_test.go`): neither key, nor overlay root, nor worker, nor workshop: no page fails, for an owner and a viewer, and the first one says what to set up.

- `internal/imagegen`: a fake fal (`httptest`, TLS) checks method, path, the key and the two privacy headers, the body of each family, data URIs and https results (fetched without the key), error bodies, timeouts, the key check and the listed prices; the settings (key write-only, revision, validation); the jobs end to end with a fake provider (references reduced and flattened, candidates and records written under `workshop/generated`, never under `content/`), the cap and the month, the restart recovery, the key file, the metrics.
- `internal/webadmin/imagegen`: rights of each role, sensitive mode, 409, key never in a page or the audit log, the trial form (multipart) to the job page and its images (`no-store`), refusals, deletion, French; with a fake workshop (`draft_test.go`): the draft-bound form (header, proposed references, skeleton, ratio and 2K), the job's draft and references, the draft's job list, refusals; "Remove background" (job, source, cap, transparent result, no model) and "Use as artwork" (opaque refusal and "with its background", audit, redirect, unbound job, deleted draft, rights).
- `internal/imagegen` (`cutout_test.go`): the `bria-rmbg` body and answer on the fake fal; `SubmitCutout` (draft and slot inherited, full-size source, record, cap, refusals).
- `internal/workshop` (`generation_test.go`): the fit (trim, scale down only, bottom-centre, opaque refusal, empty image); the targets and proposed references of a unit draft (artwork, AA4 alternate artwork) and of kind `altart`; "use" into the artwork slot (UN2 files redone) and into the `_2` slot (AA4 and AA5: square, portrait, thumbnail and frames redone); refusals (alternate artwork off, frozen, other kinds).
- `internal/webadmin/workshop` (`generation_test.go`): the links of the draft page only with the hook (editor and owner: generate; reader: the jobs), the AI source of a file, French.
- Pose sheets (batch IG7): `internal/workshop` `TestGenerationPoses` (targets, references of each sheet, refusal without an idle sheet, "use"), `internal/webadmin/imagegen` `TestPoseSheetForms` (texts, sizes, background, reasoning effort, whole references, buttons, redirects) and `TestSheetPrompts` (every sheet for every kind of attack).
- `internal/imagegen` (`local_test.go`, batch IG5): a fake ComfyUI (`httptest`) checks the uploads, the filled workflow of each run (seed, size, text, image names), the polling (5 failed reads waited out, the sixth fatal), the `output` images, the token, a refused workflow, a failed run, a run without image, a redirect, the cancel at a timeout (queue deletion, then `/interrupt` only for our own running run), the client without proxy, and the check (version, missing node types, workflows not stored); a fake OpenAI-compatible server checks the generations body, the edits multipart (two references), error bodies, the token, an address-only answer and the models check; the workflows (placeholders, editor format, rules, size limit, filling, an error instead of a panic when the references are missing, store, 20 at most, deletion refused while used, one image per job without `{{seed}}`, a stored workflow that no longer parses left out); the servers in the settings (address rules, `/v1`, kinds, 6 at most, token write-only and cleared, a token refused on another scheme, host or port, audit value, model and server of the same kind, endpoint per family, existing workflow); local jobs end to end without a fal key under a cap of 0, references by model, a server disabled while the job waits (not sent, not counted), a restart, the providers check.
- `internal/webadmin/imagegen` (`local_test.go`): the servers fieldset and the server column (save, token never shown nor audited, a model on a server of another kind refused), the workflows pages (upload, editor format, replace, download, deletion refused while used, audit without the JSON, rights), the providers check lines, the form and job of a local model, the warning of a disabled server.
- `cmd/bfserver`: the admin crawl runs with `BF_IMAGEGEN=true`; with the switch off the factory returns no module.
- No test, and no check by hand, calls the real fal to generate: it bills each image. No test calls a real image server either.
