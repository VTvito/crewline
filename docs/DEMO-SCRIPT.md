# Demo script (5 minutes)

A guided walkthrough against the seeded demo data: 15 tenders (`TENDER-2026-001` to
`TENDER-2026-015`, dates in 2026-2027), 15 job positions (`JP-2026-*`), 44 employees,
18 courses, 96 applications.

Each step gives the prompt in English and in Italian, what to click, what to point at, and
what it proves. Prompts are written to work with the current seed; the wording can vary,
the ids cannot.

## Before you start

1. Stack running: `docker compose up --build` (or `.\start-demo.ps1` on Windows), then
   open `http://localhost:5000`.
2. In the header, set **Language / Lingua** to the language you will demo in. It selects
   both the reply language and the interface strings.
3. Pick a model in **Model / Modello**. For free OpenRouter models the picker shows a
   green / amber / red availability dot; start on a green one.
4. Keep the right-hand **Agent / Agente** panel open. It is half the demo.

Total budget: four user messages, roughly 5 minutes.

---

## Step 1 — Skill gap on a tender (about 90 seconds)

**Say (EN):**

> Show me the tenders with roles still uncovered, then analyze the skill gap for the first one.

**Di' (IT):**

> Mostrami le gare con posizioni ancora scoperte, poi analizza il gap di competenze della prima.

**Point at:** the **Tool timeline** / **Timeline strumenti** section of the agent panel
while the answer streams. Two entries appear with their durations:
`list_incomplete_tenders`, then `analyze_skill_gap`.

**What it proves:** the assistant is not answering from memory. It chose two tools, ran
them in one turn against the live HR service, and composed the answer from the results —
missing skills for the tender, and the employees who best cover the required ones. The
text streams token by token while the tool timeline is already filled in, so the user can
see *what* was consulted before reading the conclusion.

---

## Step 2 — The follow-up that proves session memory (about 45 seconds)

**Say (EN):**

> And the second tender? Which courses close its gaps?

**Di' (IT):**

> E la seconda gara? Quali corsi coprono i suoi gap?

**Point at:** **Session context** / **Contesto di sessione** in the agent panel. It lists
the tenders returned by the previous call, in order. Then point at the new timeline entry
and note that the tool was called with a real id (`TENDER-2026-...`), not with the word
"second".

**What it proves:** "the second tender" is resolved server-side. The tool server kept the
list the previous tool returned, keyed by the conversation, and the agent injects it into
the prompt as a numbered index. The model translates the ordinal into an id; it never
invents one. This is what makes a conversation feel like a session rather than a series of
unrelated questions.

---

## Step 3 — A write, with confirmation (about 2 minutes)

**Say (EN):**

> Open a job position for the role Cloud Engineer, skills Azure and Kubernetes, urgency high.

**Di' (IT):**

> Apri una posizione per il ruolo Cloud Engineer, competenze Azure e Kubernetes, urgenza alta.

**What happens:** the turn stops. A confirmation card appears — **Confirmation required** /
**Conferma richiesta** — showing the tool name and every argument that will be sent, with
an expiry. Nothing has been written yet.

**Point at, before clicking:**

- The card lists the arguments: this is what will run, and it is stored on the server. The
  browser only holds a one-time token.
- The note under the card: the action runs on the hr-api service only after confirmation.

**Click:** **Confirm** / **Conferma**.

**Then say (EN):** `List the open positions` — **oppure (IT):** `Elenca le posizioni aperte`

**Point at:** the new `JP-2026-...` id in the answer, then the **Write audit** /
**Audit delle scritture** section of the agent panel, where the confirmed action now
appears with its outcome.

**What it proves:** the assistant can act, not just read, and every action passes through a
human. The arguments cannot be tampered with from the browser, the confirmation token
doubles as an idempotency key (a double-click cannot create two positions), and the
decision — confirmed or cancelled — is recorded in an audit log the user can read.

If you would rather show the refusal path, click **Cancel** / **Annulla** instead: the
action is recorded as cancelled and nothing is written.

---

## Step 4 — The agent panel (about 45 seconds)

**Click nothing. Point at the five sections, top to bottom:**

| Section (EN / IT) | What to say |
|---|---|
| **Tool timeline** / **Timeline strumenti** | Every tool of the turn, with duration and outcome. When an answer looks wrong, this is where you see which call produced it. |
| **Pending action** / **Azione in attesa** | Where writes wait. Empty unless something needs a decision. |
| **Session context** / **Contesto di sessione** | What the assistant can refer back to: the last tenders, the last employee search. |
| **Last turn metrics** / **Metriche dell'ultimo turno** | Input and output tokens, total, estimated cost, latency, number of LLM calls — per turn. |
| **Write audit** / **Audit delle scritture** | The confirmed and cancelled writes of this browser, with their outcome — the section from step 3. |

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
| The assistant answers but no tools run | The tool server is unreachable, so the tool list came back empty | `curl http://localhost:8083/health` should return `tools_count: 15`. Check `MCP_SERVER_URL` and that `MCP_SHARED_TOKEN` matches on both sides. |
| A write returns "unauthorized" | `HR_API_TOKEN` differs between the tool server and hr-api | Set the same value in both, or unset it in both for a local run. |
| "The second tender" is not resolved | The tool server restarted, or the conversation is new: the session context is in RAM | Ask for the list again; the index is rebuilt by the next `list` call. |
| Ids in the answer look like `TENDER-2025-*` | You are looking at an old screenshot or an old conversation | The current seed only contains 2026/2027 ids. |

## After the demo

- `docker compose down -v` discards both databases and resets the demo data.
- The written position persists otherwise: the HR data lives in a volume, so a second run
  starts from where the first one ended.
