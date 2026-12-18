# Demo script (5 minutes)

A guided walkthrough against the seeded demo data: 15 client engagements (`ENG-2026-001` to
`ENG-2026-015`, expected starts in 2026-2027), 15 staffing requests (`SR-2026-*`),
44 consultants, 18 courses, 96 proposals.

Each step gives the prompt in English and in Italian, what to click, what to point at, and
what it proves. Prompts are written to work with the current seed; the wording can vary,
the ids cannot.

## Before you start

1. Stack running: `docker compose up --build` (or `.\start-demo.ps1` on Windows), then
   open `http://localhost:5000`.
2. In the header, set **Language / Lingua** to the language you will demo in. It selects
   the interface strings; the replies follow the language you type in.
3. Pick a model in **Model / Modello**. For free OpenRouter models the picker shows a
   green / amber / red availability dot; start on a green one.
4. Keep the right-hand **Behind the scenes / Dietro le quinte** panel open. It is half the demo.

Total budget: four user messages, roughly 5 minutes.

---

## Step 1 — Skill gap on an engagement (about 90 seconds)

**Say (EN):**

> Show me the engagements that are still understaffed, then analyze the skill gap for the first one.

**Say (IT):**

> Mostrami gli ingaggi con ruoli ancora scoperti, poi analizza il gap di competenze del primo.

**Point at:** the steps on the line in the chat, which fold above the answer when it starts,
and the **Tool calls** / **Chiamate agli strumenti** section on the right. Two entries appear with their durations:
`list_understaffed_engagements`, then `analyze_skill_gap` (called with `ENG-2026-001`,
Cloud Migration Program, the first of the 14 understaffed engagements in the seed).

**What it proves:** the assistant is not answering from memory. It chose two tools, ran
them in one turn against the live staffing service, and composed the answer from the results —
missing skills for the engagement, and the consultants who best cover the required ones. The
text streams token by token while the tool timeline is already filled in, so the user can
see *what* was consulted before reading the conclusion.

---

## Step 2 — The follow-up that proves session memory (about 45 seconds)

**Say (EN):**

> And the second engagement? Which courses close its gaps?

**Say (IT):**

> E il secondo ingaggio? Quali corsi coprono i suoi gap?

**Point at:** **What the agent remembers** / **Cosa ricorda l'agente** on the right. It lists
the engagements returned by the previous call, in order. Then point at the new timeline entry
and note that the tool was called with a real id, not with the word "second". The id is
`ENG-2026-003`: the second item of the *understaffed* list, because `ENG-2026-002` is fully
covered and was never in it.

**What it proves:** "the second engagement" is resolved server-side. The tool server kept the
list the previous tool returned, keyed by the conversation, and the agent injects it into
the prompt as a numbered index. The model translates the ordinal into an id; it never
invents one. This is what makes a conversation feel like a session rather than a series of
unrelated questions.

---

## Step 3 — A write, with confirmation (about 2 minutes)

**Say (EN):**

> Open a staffing request for the role Cloud Engineer, skills Azure and Kubernetes, urgency high.

**Say (IT):**

> Apri una richiesta di staffing per il ruolo Cloud Engineer, competenze Azure e Kubernetes, urgenza alta.

**What happens:** the turn stops. A card appears in the chat with the signal down, at
**Waiting** / **In attesa**: **Nothing is written until you confirm** / **Nulla viene scritto
finché non confermi**. It shows every argument that will be sent, and an expiry.

**Point at, before clicking:**

- The card lists the arguments: this is what will run, and it is stored on the server. The
  browser only holds a one-time token.
- **See the exact call** / **Vedi la chiamata esatta**: the tool name and the raw arguments.
- The keyboard focus is on the card, not on the button: a stray Enter does not approve a write.

**Click:** **Confirm** / **Conferma**. The signal goes up, the line reaches **Recorded** /
**Registrata**, and the card stays in the chat as the receipt, with the new id.

**Then say (EN):** `List the open staffing requests` — **or (IT):** `Elenca le richieste di staffing aperte`

**Point at:** the new `SR-2026-...` id (`SR-2026-016` on a fresh seed) on the receipt, and the total of open requests going from 15 to 16. Then the
**Decided writes** / **Scritture decise** section on the right, where the confirmed
action now appears with its outcome.

**What it proves:** the assistant can act, not just read, and every action passes through a
human. The arguments cannot be tampered with from the browser, the confirmation token
doubles as an idempotency key (a double-click cannot create two requests), and the
decision — confirmed or cancelled — is recorded in an audit log the user can read.

If you would rather show the refusal path, click **Cancel** / **Annulla** instead: the
action is recorded as cancelled and nothing is written.

---

## Step 4 — Behind the scenes (about 45 seconds)

**Click nothing. Point at the four sections, top to bottom** (each appears once it has content):

| Section (EN / IT) | What to say |
|---|---|
| **Tool calls** / **Chiamate agli strumenti** | Every tool of the turn, with duration and outcome. When an answer looks wrong, this is where you see which call produced it. |
| **What the agent remembers** / **Cosa ricorda l'agente** | What the assistant can refer back to: the last engagements, the last consultant search. |
| **Cost of the last turn** / **Costo dell'ultimo turno** | Input and output tokens, total, estimated cost, latency, number of LLM calls — per turn. |
| **Decided writes** / **Scritture decise** | The confirmed and cancelled writes of this browser, with their outcome — the section from step 3. |

**What it proves:** the system is observable by the person using it, not only by whoever
reads the logs. Cost and latency are visible per turn, so a long conversation stays
predictable; the same numbers are persisted and can be pulled back per conversation from
`GET /conversations/<id>/trace`, and writes from `GET /audit`.

---

## If something goes wrong

| Symptom | Cause | Fix |
|---|---|---|
| The answer never starts, or you get "model overloaded" | Free models on OpenRouter are shared and frequently saturated | Open the model picker and choose another model — prefer a green dot. A model that just failed is marked red immediately. |
| The model picker is empty or shows only a default | The catalog could not be fetched: missing or invalid API key, or no network | Check `OPENROUTER_API_KEY` (or `OPENAI_API_KEY` with `LLM_PROVIDER=openai`) in `flask-agent/.env` and restart the agent. `GET /health` tells you whether the tool server is reachable; the key problem shows up as an authentication error in the chat. |
| The assistant answers but no tools run | The tool server is unreachable, so the tool list came back empty | `curl http://localhost:8083/health` should return `tools_count: 15`. Check `MCP_SERVER_URL`. |
| Every tool in the timeline fails with `unauthorized` | `MCP_SHARED_TOKEN` differs between Flask and the tool server (`/list_tools` needs no token, so the tools are still discovered) | Set the same value on both sides and restart them. |
| A confirmed write fails with `upstream_error` and `HTTP 401` | `STAFFING_API_TOKEN` differs between the tool server and staffing-api | Set the same value in both, or unset it in both for a local run. |
| "The second engagement" is not resolved | The tool server restarted, or the conversation is new: the session context is in RAM | Ask for the list again; the index is rebuilt by the next `list` call. |
| Ids in the answer look like `ENG-2025-*` | The model made the id up, or you reopened a conversation that predates a data reset | Every engagement and staffing request in the seed is a `2026` id (`ENG-2026-*`, `SR-2026-*`). Ask for the list again. |

## After the demo

- `docker compose down -v` discards both databases and resets the demo data.
- The written staffing request persists otherwise: the staffing data lives in a volume, so a
  second run starts from where the first one ended.
