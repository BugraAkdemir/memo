package app

import (
	"context"
	"errors"
	"fmt"
	"memo/internal/logx"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"memo/internal/agent/tools"
	"memo/internal/api"
	"memo/internal/bysystem"
	"memo/internal/config"
	"memo/internal/memory"
	"memo/internal/memory/mdmirror"
	"memo/internal/memory/memcmd"
	"memo/internal/models"
	"memo/internal/truncate"
)

// isEmbeddingBackendDown reports whether err means the embedding endpoint is
// simply unreachable (no local embedding server running). This is expected when
// the user runs an API/Orchestra-only setup, so we log it but don't surface a
// scary "memory error" toast on every single message.
// projectReplyStoreChars caps the assistant reply stored with a project turn.
const projectReplyStoreChars = 1500

func isEmbeddingBackendDown(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, memory.ErrNoEmbeddingModel) || errors.Is(err, bysystem.ErrAnotherPerson) {
		return true
	}
	msg := err.Error()
	return strings.Contains(msg, "connection refused") ||
		strings.Contains(msg, "connect: connection refused") ||
		strings.Contains(msg, "no such host") ||
		strings.Contains(msg, "context deadline exceeded") ||
		strings.Contains(msg, "EOF")
}

// isLLMErrorReply reports whether reply is one of callLLM's synthetic
// "⚠️ ..." error strings (model not loaded, provider error, empty response,
// unreadable attachment, etc.) rather than a genuine model response. Every
// error path in llm.go and chat.go consistently uses this prefix — the same
// convention the streaming path's recordStreamError relies on — so it's a
// reliable signal that reply must not be indexed into RAG memory.
func isLLMErrorReply(reply string) bool {
	return strings.HasPrefix(reply, "⚠️")
}

func (a *App) saveMemoryAsync(sc memory.Scope, userMsg, reply string) {
	if reply == "" || isLLMErrorReply(reply) || !a.GetMemoryEnabled() {
		return
	}
	// Shutdown() closes memorySaveCh once webSrv.Stop() returns — but that
	// only waits on each HTTP handler's own call stack, not on a detached
	// background goroutine a handler already started (a streaming reply's
	// own goroutine can still be finishing finishStream/saveMemoryAsync
	// after the request itself has ended). A send racing that close panics
	// ("send on closed channel"); recovering it right here — instead of
	// letting it propagate into whatever unrelated streaming goroutine
	// happens to be running this call, where recoverStreamPanic would
	// report it as a generic "internal error" mid-turn — keeps the failure
	// correctly attributed and makes the loss observable instead of
	// silent (BUG_REPORT.md RC-7). Narrow shutdown-timing window; doesn't
	// happen on a normal, running backend.
	defer func() {
		if r := recover(); r != nil {
			logx.Printf("WARN: memory save skipped (shutting down): %v", r)
		}
	}()
	select {
	case a.memorySaveCh <- saveTask{scope: sc, userMsg: userMsg, reply: reply}:
	case <-time.After(2 * time.Second):
		logx.Info("WARN: memory save channel full, dropping")
		a.emitEvent("memory:error", "Hafıza kaydetme kuyruğu dolu; bu mesaj hatırlanmayabilir")
	}
}

func (a *App) memorySaveWorker() {
	for task := range a.memorySaveCh {
		// Recovered per-task, not once around the whole loop: a panic while
		// saving one turn must not permanently kill every future save for
		// the rest of the process's life (memorySaveCh keeps filling until
		// full, then silently drops — see saveMemoryAsync). See recoverPanic
		// (app.go) for why this matters even inside an already-`go`-started
		// worker.
		func() {
			defer recoverPanic("memorySaveWorker/saveMemorySync")
			// Deleted meanwhile, perhaps together with all Memo learned in it.
			if a.chatDeleted(task.scope.ChatID()) {
				return
			}
			a.saveMemorySync(a.lifecycleCtx, task.scope, task.userMsg, task.reply)
		}()
	}
}

// storeForSave returns the open store. While it is being opened or swapped
// (the first seconds after a start, or when the embedding model starts or
// stops) it waits for it: a turn said in that moment must not be lost.
func (a *App) storeForSave(ctx context.Context) *memory.Store {
	deadline := time.Now().Add(30 * time.Second)
	for {
		a.storeMu.RLock()
		store := a.store
		a.storeMu.RUnlock()
		if store != nil || !a.storeOpening() || time.Now().After(deadline) || ctx.Err() != nil {
			return store
		}
		time.Sleep(100 * time.Millisecond)
	}
}

func (a *App) storeOpening() bool {
	if a.storeSwapping.Load() {
		return true
	}
	if a.memoryStoreReady == nil {
		return false
	}
	select {
	case <-a.memoryStoreReady:
		return false
	default:
		return true
	}
}

func (a *App) saveMemorySync(ctx context.Context, sc memory.Scope, userMsg, reply string) {
	if !a.GetMemoryEnabled() {
		return
	}
	start := time.Now()

	// BUG-L1: pure acks/greetings ("tamam", "ok", "selam") with a short
	// reply add only RAG noise. Explicit /remember (SaveExplicit) never
	// reaches this path. Near-duplicate cosine skip in store.SaveInteraction
	// still applies to everything that does get saved.
	if memory.IsLowValueTurn(userMsg, reply) {
		logx.Printf("MEMORY SAVE SKIPPED: low-value interaction (%d chars)", len(userMsg))
		return
	}

	// A project turn never goes to the optional decision model: that would send
	// the project's conversation to a side provider the project chat itself
	// did not choose. The deterministic filters above and the store's own
	// near-duplicate check still apply.
	if !sc.InProject() && !a.decisionAllows(ctx, memoryDecisionPrompt, userMsg) {
		return
	}

	// The reference is taken without holding the lock, so that the heavy
	// embedding I/O below does not block concurrent memory reads/writes.
	store := a.storeForSave(ctx)
	if store == nil {
		logx.Info("MEMORY SAVE SKIPPED: store not initialized")
		a.emitEvent("memory:error", "Hafıza kaydedilemedi: depo başlatılmamış")
		return
	}

	mctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()

	if sc.InProject() {
		// A coding turn's reply can be a whole diff. Retrieval only ever shows the
		// user's side (BuildMemoryBlock strips the reply), so keep a short excerpt.
		reply = truncate.Text(reply, projectReplyStoreChars)
	}
	err := store.SaveInteraction(mctx, sc, userMsg, reply)
	if err != nil {
		// The embedding model was started or stopped right now and this store
		// closed under the save: the turn goes into the one that took over.
		if next := a.storeForSave(ctx); next != nil && next != store {
			err = next.SaveInteraction(mctx, sc, userMsg, reply)
		}
	}
	if err != nil {
		// Not the embedding model being away — then the turn is saved without
		// a vector. The memory itself could not be written.
		logx.Printf("LATENCY app.memory_save_sync total_ms=%d status=error", time.Since(start).Milliseconds())
		logx.Printf("MEMORY SAVE FAILED: %v", err)
		a.emitEvent("memory:error", a.t("Hafıza kaydedilemedi: ", "Could not save to memory: ")+err.Error())
	} else {
		logx.Printf("LATENCY app.memory_save_sync total_ms=%d status=ok", time.Since(start).Milliseconds())
		logx.Printf("Memory saved: %d chars → %d chars reply", len(userMsg), len(reply))
		// Only signal here, once the async save has actually completed — lets
		// clients (e.g. the terminal REPL) show a "memory saved" confirmation
		// that's tied to a real write instead of just assuming it happened.
		a.emitEvent("memory:saved", "")
		a.syncMu.RLock()
		sm := a.syncManager
		a.syncMu.RUnlock()
		if sm != nil {
			sm.Increment()
		}
		// Fired off, not awaited: extraction can take as long as callLLM's own
		// budget (up to 300s for an external provider/orchestra call), and
		// memorySaveWorker is a single goroutine draining every queued save —
		// blocking it here would back up every other chat's save behind this
		// one turn's extraction call. queueFactExtraction batches it so the
		// call fires once per FactExtractionEveryNTurns turns, not every turn.
		// Durable *personal* facts about the user are a general-chat feature: a
		// project chat must not learn (or pin) anything about the person.
		if !sc.InProject() {
			a.queueFactExtraction(ctx, sc.ChatID(), userMsg)
		}
	}
}

// factExtractionSystemPrompt drives a narrow, single-purpose LLM call: pull
// zero or more durable personal facts out of one chat turn. Deliberately not
// asked of the same call that generates the user-facing reply (e.g. via an
// inline tag) — that would tie memory's reliability to the same "does the
// model reliably follow a formatting instruction" fragility that makes agent
// mode not yet fully stable. This runs as its own request, and NONE is the
// expected, common-case output (most turns — greetings, small talk — have
// nothing worth pinning), which is why the format is plain text with an
// explicit sentinel rather than JSON: it must degrade gracefully across every
// provider/local model this app supports, including ones with no reliable
// JSON/structured-output mode.
const factExtractionSystemPrompt = `You extract durable personal facts about the user from a single chat turn, for long-term memory.

Extract a fact only if it will still be true weeks or months from now:
identity, relationships, pets, ongoing preferences, recurring habits,
biographical details (birthday, job, location, etc).

Do NOT extract: greetings, small talk, one-off requests, questions,
opinions about this conversation, or anything temporary.

Rules:
- One fact per line, nothing else. No numbering, no markdown, no explanation.
- Each fact must be a short, self-contained, third-person statement
  (e.g. "User's dog is named Zeytin", not "my dog is named Zeytin").
- Write each fact in the language the user wrote in. For the Turkish message
  "köpeğimin adı Zeytin" that is: Kullanıcının köpeğinin adı Zeytin
- If nothing is worth remembering long-term, output exactly: NONE

You may also get a numbered list of facts that are already known.
- Never repeat a known fact.
- If the new messages make a known fact outdated or correct it (a new city,
  job, amount, date, name), output one line: REPLACE <number>: <the new fact>
- Use REPLACE only when the old fact is no longer true. A second fact about
  the same subject (another pet, another hobby) is a plain line.`

const (
	maxExtractedFactsPerTurn = 5
	maxExtractedFactLength   = 300 // bytes
	// maxKnownFactsOffered is how many of the closest known facts extraction
	// sees, so it can say which one a new statement replaces.
	maxKnownFactsOffered = 15
)

// extractAndPinFacts is fired off in its own goroutine by its caller (see
// saveMemorySync) after a turn is already saved and shown to the user, so a
// slow, wrong, or failed extraction can never affect the user-visible
// response, and never blocks the single memorySaveWorker goroutine behind
// it — it only ever adds to what tomorrow's system prompts know. Extracted
// facts are pinned via SaveExplicitMemory, which makes them show up in every
// future prompt unconditionally through GetPinnedFacts/retrieveMemory,
// bypassing RAG ranking entirely. See AGENTS.md's Known Pitfalls, Memory /
// Vector Store section (2026-07-15 entries) for the bug class this exists to
// close: every chat turn saves with equal importance by default, so a fact
// stated casually has no way to stand out from routine chit-chat under pure
// retrieval ranking.
//
// With a configured decision model, extraction uses that provider/model directly
// and nothing else when it fails: what the person said does not go to a provider
// they did not choose for it. Otherwise it routes through callLLM
// (Orchestra → external provider → local model, same
// priority chain as regular chat) rather than reaching into a.providerRouter
// directly — this exact shortcut was already found and fixed once in this
// package (ImportMemoryFromText, memory_import.go, 2026-07-13): bypassing
// callLLM means a local-only setup (no external provider configured — this
// app's core "local-first" use case) gets a nil providerRouter and the
// feature silently never runs at all. callLLM also applies its own
// appropriate per-branch timeout (120–300s) — this must not wrap that in a
// shorter timeout of its own, or it would truncate callLLM's budget instead.
// extractAndPinFacts only feeds the user's own message to the extraction
// call, never the assistant's reply. BUG-H4: the reply can carry third-party
// information the assistant surfaced via a tool call (e.g. it read out a
// WhatsApp group's contents) — feeding that alongside "User: ...\nAssistant:
// ..." let the extraction model confuse a fact about someone else entirely
// with a durable fact about the user, permanently pinning it into every
// future prompt (pinned facts bypass RAG ranking entirely). The user's own
// words are always genuinely about the user, which the assistant's reply is
// not guaranteed to be.
//
// chatID is where userMsg was said, kept with each fact. It reports false when
// a chat message took the model before it answered, so the text is still to
// be read; any other failure is not worth a second try.
func (a *App) extractAndPinFacts(ctx context.Context, chatID, userMsg string, turns int) bool {
	if !a.factLearningOn() {
		return true
	}

	// Registered so a subsequent real chat message can preempt this call
	// before it reaches the local model — see preemptBackgroundLLM (llm.go)
	// and BUG_REPORT TD-2.
	bgCtx, done := a.beginBackgroundLLMCall(ctx)
	defer done()

	known := a.closestKnownFacts(ctx, userMsg)
	if window := a.compactTurnWindow(ctx); window > 0 {
		// The instructions, the known facts and the answer need room too.
		userMsg = clipToTokens(userMsg, window/4)
		known = known[:min(len(known), 5)]
	}
	input := fmt.Sprintf("User messages:\n%s", userMsg)
	if len(known) > 0 {
		var b strings.Builder
		b.WriteString("Known facts:\n")
		for i, k := range known {
			fmt.Fprintf(&b, "%d. %s\n", i+1, strings.Join(strings.Fields(k.Content), " "))
		}
		input = b.String() + "\n" + input
	}
	msgs := []api.Message{
		api.NewTextMessage("system", factExtractionSystemPrompt),
		api.NewTextMessage("user", input),
	}
	reply2, chosen, err := a.askDecisionModel(bgCtx, factExtractionSystemPrompt, input)
	if err != nil {
		logx.Printf("MEMORY: decision extraction unavailable: %v", err)
		return bgCtx.Err() == nil || ctx.Err() != nil
	}
	if !chosen {
		reply2 = a.callLLM(bgCtx, msgs, categoryFactExtraction)
	}
	if isLLMErrorReply(reply2) {
		// Best-effort enhancement, not a core save path — log only, never
		// surface as memory:error (that event means "a message may not be
		// remembered at all", which isn't true here: SaveInteraction already
		// succeeded before this ever runs).
		logx.Printf("MEMORY: fact extraction skipped: %s", reply2)
		return bgCtx.Err() == nil || ctx.Err() != nil
	}

	facts := parseExtractedFacts(reply2, turns)
	if len(facts) == 0 || a.chatDeleted(chatID) {
		return true // nothing to keep, or the chat was deleted meanwhile
	}

	// Dedup against what's already pinned (see BUG-M6): the same durable
	// fact gets re-extracted on every turn it's still relevant to (a name,
	// city, job), and since pinned facts bypass RAG ranking entirely and
	// have a fixed cap, unchecked duplicates crowd out real one-off facts.
	// Refetched once per call (not cached) so it also catches duplicates
	// created within this same batch of facts.
	pinned := a.pinnedFactTexts(ctx)
	rejected := a.rejectedFacts(ctx)
	for _, line := range facts {
		fact, old := resolveReplacement(line, known)
		if fact == "" {
			continue
		}
		key := normalizeFactText(fact)
		if _, dup := pinned[key]; dup {
			logx.Printf("MEMORY: skipping duplicate extracted fact (%d chars)", len(fact))
			continue
		}
		if slices.ContainsFunc(rejected, func(r string) bool { return repeatsRejected(fact, r) }) {
			logx.Printf("MEMORY: not learning again what was deleted (%d chars)", len(fact))
			continue
		}
		if err := a.saveLearnedFact(ctx, chatID, fact, old); err != nil {
			logx.Printf("MEMORY: failed to pin extracted fact: %v", err)
			continue
		}
		pinned[key] = struct{}{}
	}
	return true
}

// repeatsRejected reports whether fact says again what a person deleted. A
// fact with a new word in it (another city) is a correction and may be learned.
func repeatsRejected(fact, rejected string) bool {
	if normalizeFactText(fact) == normalizeFactText(rejected) {
		return true
	}
	if !memory.NearDuplicateContent(rejected, fact) {
		return false
	}
	old := memcmd.Words(rejected)
	for _, w := range memcmd.ContentWords(fact) {
		if !slices.ContainsFunc(old, func(o string) bool { return memcmd.SameWord(w, o) }) {
			return false
		}
	}
	return true
}

// closestKnownFacts returns the general pool's pinned facts closest to what
// was just said. Project facts are left out: a personal statement never
// replaces those.
func (a *App) closestKnownFacts(ctx context.Context, userMsg string) []memory.MemoryResult {
	a.storeMu.RLock()
	store := a.store
	a.storeMu.RUnlock()
	if store == nil {
		return nil
	}
	kctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	known, err := store.GetPinnedFactsRanked(kctx, memory.ProjectScope(""), userMsg, maxKnownFactsOffered)
	if err != nil {
		logx.Printf("MEMORY: known facts for extraction: %v", err)
		return nil
	}
	return known
}

var replaceLineRe = regexp.MustCompile(`(?i)^replace\s*[#<\[]?(\d+)[>\]]?\s*[:\-–]\s*(.+)$`)

// resolveReplacement reads one extracted line: a plain fact, or "REPLACE n:
// fact" naming the known fact it makes outdated. old is that fact's id, ""
// when the line replaces nothing — also when the number was not offered or
// the two have no word in common, because then the model has mixed up the
// numbers and the new fact is simply saved next to the old one.
func resolveReplacement(line string, known []memory.MemoryResult) (fact, old string) {
	m := replaceLineRe.FindStringSubmatch(line)
	if m == nil {
		if strings.HasPrefix(strings.ToLower(line), "replace ") {
			return "", "" // a broken instruction, not a fact
		}
		return line, ""
	}
	fact = strings.TrimSpace(m[2])
	n, err := strconv.Atoi(m[1])
	if err != nil || n < 1 || n > len(known) || !sameSubject(known[n-1].Content, fact) {
		return fact, ""
	}
	return fact, known[n-1].ID
}

// subjectStop are words every extracted fact has, which say nothing about
// what it is about.
var subjectStop = map[string]bool{"user": true, "the": true, "has": true, "and": true, "kullanici": true, "kullanicinin": true, "bir": true}

func sameSubject(a, b string) bool {
	words := map[string]bool{}
	for _, w := range memcmd.Words(a) {
		if len([]rune(w)) > 2 && !subjectStop[w] {
			words[w] = true
		}
	}
	for _, w := range memcmd.Words(b) {
		if words[w] {
			return true
		}
	}
	return false
}

// saveLearnedFact pins a fact Memo picked up itself. With old it takes that
// fact's place, unless a person wrote or edited the old one: then both stay,
// and the newer one counts (see the note in FormatMemoriesUserOnly).
func (a *App) saveLearnedFact(ctx context.Context, chatID, fact, old string) error {
	a.storeMu.RLock()
	store := a.store
	a.storeMu.RUnlock()
	if store == nil {
		return fmt.Errorf("memory store not initialized")
	}
	sctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	_, replaced, err := store.LearnFact(sctx, memory.AllProjects.InChat(chatID), fact, old)
	if err != nil {
		return err
	}
	if replaced {
		logx.Printf("MEMORY: a newer statement replaced fact %s", old)
	}
	a.notifyMemoryNotes()
	return nil
}

// pinnedFactTexts returns the normalized text of every currently pinned
// fact, for extractAndPinFacts' dedup check. Returns an empty (non-nil) set
// on any failure to read the store, so callers never skip pinning due to a
// transient read error.
func (a *App) pinnedFactTexts(ctx context.Context) map[string]struct{} {
	a.storeMu.RLock()
	store := a.store
	a.storeMu.RUnlock()
	set := make(map[string]struct{})
	if store == nil {
		return set
	}
	pinned, err := store.GetPinnedFacts(ctx, memory.AllProjects)
	if err != nil {
		logx.Printf("MEMORY: dedup check GetPinnedFacts: %v", err)
		return set
	}
	for _, p := range pinned {
		set[normalizeFactText(p.Content)] = struct{}{}
	}
	return set
}

// normalizeFactText makes two differently-cased/punctuated but otherwise
// identical fact strings compare equal for dedup purposes.
func normalizeFactText(s string) string {
	return strings.TrimRight(strings.ToLower(strings.TrimSpace(s)), ".!? ")
}

// factListMarkerPrefixes are stripped from the front of an extracted line
// before it's checked for emptiness/NONE — a defense against a model that
// ignores the "no numbering, no markdown" instruction and emits "1. fact" or
// "* fact" instead of a bare line. Longest-first within each style so e.g.
// "10." doesn't get half-stripped into "0.".
var factListMarkerPrefixes = []string{"- ", "* ", "• ", "-", "*", "•"}

// parseExtractedFacts turns the extraction call's raw text output into a
// bounded, sanitized list of facts. Nothing here trusts the model's output
// format blindly — a misbehaving or hallucinating model must not be able to
// flood the pinned-facts list (capped), inject arbitrarily long garbage
// into a system prompt (capped per fact), or leave stray list-marker
// artifacts that would then sit in every future system prompt forever, since
// pinned facts bypass the RAG relevance decay a normal memory would age out
// under. turns is how many chat turns' text this raw output covers (1 for
// the per-turn path, N for a batched FactExtractionEveryNTurns call): the
// count cap scales with it so batching doesn't silently shrink the budget
// from maxExtractedFactsPerTurn-per-turn to maxExtractedFactsPerTurn total
// (BUG-SCAN7).
func parseExtractedFacts(raw string, turns int) []string {
	if turns < 1 {
		turns = 1
	}
	limit := maxExtractedFactsPerTurn * turns
	var facts []string
	for line := range strings.SplitSeq(raw, "\n") {
		line = strings.TrimSpace(line)
		line = stripFactListMarker(line)
		if line == "" || strings.EqualFold(line, "none") {
			continue
		}
		line = cutFact(line)
		facts = append(facts, line)
		if len(facts) >= limit {
			break
		}
	}
	return facts
}

// stripFactListMarker removes one leading list-style marker: a dash/asterisk/
// bullet ("-", "*", "•"), or a numbered prefix ("1.", "12)", etc).
func stripFactListMarker(line string) string {
	for _, p := range factListMarkerPrefixes {
		if strings.HasPrefix(line, p) {
			return strings.TrimSpace(line[len(p):])
		}
	}
	i := 0
	for i < len(line) && line[i] >= '0' && line[i] <= '9' {
		i++
	}
	if i > 0 && i < len(line) && (line[i] == '.' || line[i] == ')') {
		return strings.TrimSpace(line[i+1:])
	}
	return line
}

// mergePinnedFirst puts the ranked pinned facts ahead of the similarity-search
// results and removes from the latter whatever the former already says.
//
// Pinned facts go FIRST, not appended at the end: BuildSystemPrompt (internal/
// identity) truncates the formatted memory block from the tail once it exceeds
// its token budget — appending would make pinned facts the first thing dropped
// for exactly the heavy users (large RAG history + many pinned facts) who most
// need them protected.
//
// A search hit is dropped when it is the same row, when it only re-states a
// pinned fact in different words (exact-ID was the only dedup once, so "kedimin
// adı Zeytin" pinned and the conversational turn it came from both landed in
// the prompt), or when it is itself a pinned fact. The last case is what holds
// config.Memory.PinnedFactsPerTurn: the ranked list is already the top N of the
// pinned facts for this query, so a pinned fact reaching us through the search
// is one that list deliberately left out, and letting it back in made the
// prompt carry N+1 (it showed up as a ~2% failure of
// TestIntegration_MemoryBlock_CappedAndUserOnly, in every failing run and in no
// passing one).
func mergePinnedFirst(pinned, retrieved []memory.MemoryResult) []memory.MemoryResult {
	seen := make(map[string]struct{}, len(pinned))
	merged := make([]memory.MemoryResult, 0, len(pinned)+len(retrieved))
	for _, p := range pinned {
		merged = append(merged, p)
		seen[p.ID] = struct{}{}
	}
	for _, r := range retrieved {
		if _, dup := seen[r.ID]; dup {
			continue
		}
		if r.Source == "explicit" && r.Importance >= 5 {
			continue
		}
		nearDup := false
		for _, p := range pinned {
			if memory.NearDuplicateContent(p.Content, r.Content) {
				nearDup = true
				break
			}
		}
		if !nearDup {
			merged = append(merged, r)
		}
	}
	return merged
}

func (a *App) retrieveMemory(ctx context.Context, sc memory.Scope, query string) []memory.MemoryResult {
	if !tools.MemoryAllowed(ctx) {
		return nil // an account without the permission: a question is no way around it
	}
	a.storeMu.RLock()
	defer a.storeMu.RUnlock()
	if a.store == nil {
		logx.Info("Memory: store not initialized, skipping retrieve")
		return nil
	}
	start := time.Now()
	rctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	m, err := a.store.RetrieveContext(rctx, sc, query, a.cfg.Memory.TopK, a.cfg.Memory.MinSimilarity)
	if err != nil {
		logx.Printf("LATENCY app.retrieve_memory total_ms=%d status=error", time.Since(start).Milliseconds())
		logx.Printf("MEMORY RETRIEVE FAILED: %v", err)
		// Embedding backend unreachable is expected in API/Orchestra-only mode —
		// degrade silently instead of flooding the UI with error toasts.
		if !isEmbeddingBackendDown(err) {
			a.emitEvent("memory:error", a.t("Hafıza okunamadı: ", "Could not read memory: ")+err.Error())
		}
		// Use a fresh bounded DB-only budget: the embedding timeout may have
		// exhausted rctx, but must not also disable lexical and pinned recall.
		lexCtx, lexCancel := context.WithTimeout(ctx, 5*time.Second)
		var lexErr error
		m, lexErr = a.store.RetrieveLexicalContext(lexCtx, sc, query, a.cfg.Memory.TopK)
		lexCancel()
		if lexErr != nil {
			logx.Printf("MEMORY: lexical fallback: %v", lexErr)
		}
	}

	// Pinned facts (explicit saves, importance=5) have a share of their own
	// — never subject to RetrieveContext's topK/similarity ranking — so a core
	// personal fact can't be crowded out by routine conversational noise. Uses
	// its own timeout rather than reusing rctx: RetrieveContext can itself
	// spend most of a shared budget on multi-embed compound-query
	// decomposition, which would otherwise leave GetPinnedFacts almost no
	// time and silently break the "unconditional" guarantee under load.
	pinCtx, pinCancel := context.WithTimeout(ctx, 5*time.Second)
	rankPinned := a.store.GetPinnedFactsRanked
	if err != nil {
		rankPinned = a.store.GetPinnedFactsByWords // don't wait for the same outage twice
	}
	pinned, pinErr := rankPinned(pinCtx, sc, query, a.cfg.Memory.PinnedFactsPerTurn)
	pinCancel()
	if pinErr != nil {
		logx.Printf("MEMORY: GetPinnedFactsRanked: %v", pinErr)
	} else if len(pinned) > 0 {
		m = mergePinnedFirst(pinned, m)
	}

	logx.Printf("LATENCY app.retrieve_memory total_ms=%d returned=%d", time.Since(start).Milliseconds(), len(m))
	if len(m) > 0 {
		best := m[0].Similarity
		for _, r := range m[1:] {
			if r.Similarity > best {
				best = r.Similarity
			}
		}
		logx.Printf("Memory: found %d relevant memories (best=%.0f%%)", len(m), best*100)
	}
	return m
}

func (a *App) reinitMemoryStore(client *api.Client, model string) {
	// Remember the old store, then set a.store = nil so read-side guards
	// (retrieveMemory etc.) return early while we build the replacement.
	// If NewStore fails we restore the old store; on success we close the
	// old one under lock and swap in the new one — no permanent nil window.
	a.storeSwapping.Store(true) // saves wait for the new store (storeForSave)
	defer a.storeSwapping.Store(false)
	a.storeMu.Lock()
	oldStore := a.store
	a.store = nil
	a.storeMu.Unlock()

	// Read the memory settings under cfgMu: this runs on the embedding
	// startup goroutine, and config.Save (any settings write) normalizes
	// a.cfg in place while holding cfgMu — reading unlocked raced it.
	a.cfgMu.RLock()
	memCfg := a.cfg.Memory
	a.cfgMu.RUnlock()

	// Only the dedicated embedding server's model is known by name; any other
	// client here is the placeholder used while that server is not running.
	a.clientMu.RLock()
	dedicated := client != nil && client == a.embeddingClient
	modelFile := ""
	if dedicated {
		modelFile = a.embeddingModelFile
	}
	a.clientMu.RUnlock()

	embeddingFunc := memory.NewEmbeddingFunc(client, model)
	newStore, err := memory.NewStore(memory.StoreConfig{
		Dir:                 memCfg.PersistDir,
		Dimension:           memCfg.EmbeddingDimension,
		EmbeddingFunc:       embeddingFunc,
		EmbeddingModel:      modelFile,
		DreamSettings:       a.dreamSettings,
		RecencyHalfLifeDays: memCfg.RecencyHalfLifeDays,
		SnapshotDir:         config.DataPath("backups"),
	})
	if err != nil {
		logx.Printf("WARN: memory re-init: %v (restoring old store)", err)
		a.emitEvent("memory_store_error", err.Error())
		a.storeMu.Lock()
		a.store = oldStore
		a.storeMu.Unlock()
		return
	}

	newStore.SetConsolidationFunc(a.mergeMemoriesLLM)
	newStore.SetDreamFunc(a.dreamPinnedFactsLLM)

	a.storeMu.Lock()
	if oldStore != nil {
		if err := oldStore.Close(); err != nil {
			logx.Printf("WARN: memory store close during re-init: %v", err)
		}
	}
	a.store = newStore
	a.storeMu.Unlock()
	if dedicated {
		// Embed what was saved while no model was there, or by another one.
		newStore.KickBackfill()
	}
	logx.Info("Memory store re-initialized")
}

// DebugMemorySearch searches memory WITHOUT similarity filter — for
// debugging. Also merges in the pinned facts that fit it best
// (GetPinnedFactsRanked) the same way retrieveMemory does for the real chat
// path — otherwise this panel mislabels a pinned fact as a plain "Vektör"/
// "FTS" match whenever it also happens to score well on the hybrid search
// below, giving no visibility into which results are actually guaranteed to
// be injected into every prompt versus merely similarity-matched.
func (a *App) DebugMemorySearch(query string) []memory.MemoryResult {
	a.storeMu.RLock()
	defer a.storeMu.RUnlock()
	if a.store == nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	results := a.store.DebugSearch(ctx, query, 10)

	pinned, err := a.store.GetPinnedFactsRanked(ctx, memory.AllProjects, query, 10)
	if err != nil {
		logx.Printf("MEMORY: DebugMemorySearch pinned facts: %v", err)
		return results
	}
	seen := make(map[string]struct{}, len(pinned))
	merged := make([]memory.MemoryResult, 0, len(pinned)+len(results))
	for _, p := range pinned {
		merged = append(merged, p)
		seen[p.ID] = struct{}{}
	}
	for _, r := range results {
		if _, dup := seen[r.ID]; !dup {
			merged = append(merged, r)
		}
	}
	return merged
}

// GetKnownFacts returns every currently pinned fact about the user — the
// Settings > Memory tab's read-only "what Memo knows about you" view. Purely
// for the user's own inspection/debugging of the RAG pipeline (are the
// facts Dream/consolidation produced actually correct, is anything stale or
// wrong) — this list is never sent to a model itself; the real chat path
// already decides what to inject per turn via GetPinnedFactsRanked, and
// this call doesn't touch that path at all.
func (a *App) GetKnownFacts() []memory.MemoryResult {
	a.storeMu.RLock()
	defer a.storeMu.RUnlock()
	if a.store == nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	facts, err := a.store.GetPinnedFacts(ctx, memory.AllProjects)
	if err != nil {
		logx.Printf("MEMORY: GetKnownFacts: %v", err)
		return nil
	}
	return a.nameProjects(facts)
}

// nameProjects fills in the names of the projects memories belong to, for the
// screens that list them.
func (a *App) nameProjects(ms []memory.MemoryResult) []memory.MemoryResult {
	var names map[string]string
	for i, m := range ms {
		if m.ProjectID == "" {
			continue
		}
		if names == nil {
			names = map[string]string{}
			for _, p := range a.projectManager().Registered() {
				names[p.ID] = projectDisplayName(p)
			}
		}
		ms[i].ProjectName = names[m.ProjectID]
	}
	return ms
}

// GetMemoryCount returns the number of stored memory entries.
func (a *App) GetMemoryCount() int {
	a.storeMu.RLock()
	defer a.storeMu.RUnlock()
	if a.store == nil {
		return 0
	}
	return a.store.Count()
}

// ClearAllMemory removes all stored memory entries.
func (a *App) ClearAllMemory() error {
	a.dropMemoryTexts(nil, true)
	a.storeMu.Lock()
	defer a.storeMu.Unlock()
	if a.store == nil {
		return fmt.Errorf("no memory store")
	}
	logx.Info("Clearing all memory...")
	a.dropLearnItems()
	defer a.notifyMemoryNotes()
	return a.store.ClearAll()
}

// ClearChatHistoryMemory deletes the kept conversations and mails, not the
// saved facts. Unlike ClearAllMemory it can be restored.
func (a *App) ClearChatHistoryMemory() (n int, err error) {
	err = a.withStore(func(ctx context.Context, st *memory.Store) error {
		n, err = st.ForgetHistory(ctx)
		return err
	})
	if n > 0 {
		a.dropDeletedMemoryTexts()
	}
	return n, err
}

// ListMemoryFiles lists the on-disk gob files in the memory store.
func (a *App) ListMemoryFiles() []memory.GobFileInfo {
	a.storeMu.RLock()
	defer a.storeMu.RUnlock()
	if a.store == nil {
		return nil
	}
	return a.store.ListGobFiles()
}

// DeleteMemoryFile deletes a specific gob file from the memory store.
func (a *App) DeleteMemoryFile(relPath string) error {
	logx.Printf("Deleting memory file: %s", relPath)
	err := a.withStore(func(_ context.Context, st *memory.Store) error { return st.DeleteGobFile(relPath) })
	if err == nil {
		a.dropDeletedMemoryTexts()
		a.notifyMemoryNotes()
	}
	return err
}

// GetMemorySettings returns memory configuration.
func (a *App) GetMemorySettings() config.MemoryConfig {
	return a.cfg.Memory
}

// UpdateMemorySettings updates topK and minSimilarity in the memory config.
func (a *App) UpdateMemorySettings(topK int, minSimilarity float32) error {
	if topK < 1 || topK > 50 {
		return fmt.Errorf("top_k must be between 1 and 50")
	}
	if minSimilarity <= 0 || minSimilarity > 1 {
		return fmt.Errorf("min_similarity must be between 0.01 and 1")
	}

	if err := a.updateConfig(func(cfg *config.AppConfig) {
		cfg.Memory.TopK = topK
		cfg.Memory.MinSimilarity = minSimilarity
	}); err != nil {
		return err
	}
	logx.Printf("Memory settings updated: top_k=%d min_similarity=%.2f", topK, minSimilarity)
	return nil
}

// GetMemoryEnabled reports whether memory is enabled.
func (a *App) GetMemoryEnabled() bool {
	a.cfgMu.RLock()
	defer a.cfgMu.RUnlock()
	return a.cfg.Memory.MemoryEnabled
}

// dreamSettings is memory.DreamSettingsFunc's App-side implementation —
// wired into memory.StoreConfig by reinitMemoryStore. Reads under cfgMu
// since Settings can change these values concurrently with
// runDreamScheduler reading them on its own goroutine.
func (a *App) dreamSettings() (initialDelay, interval time.Duration, enabled bool) {
	a.cfgMu.RLock()
	defer a.cfgMu.RUnlock()
	return time.Duration(a.cfg.Memory.DreamInitialDelayMinutes) * time.Minute,
		time.Duration(a.cfg.Memory.DreamIntervalHours) * time.Hour,
		a.cfg.Memory.DreamEnabled
}

// GetMemoryDreamSettings returns Dream's current Settings-tab state.
func (a *App) GetMemoryDreamSettings() (enabled bool, initialDelayMinutes, intervalHours int) {
	a.cfgMu.RLock()
	defer a.cfgMu.RUnlock()
	return a.cfg.Memory.DreamEnabled, a.cfg.Memory.DreamInitialDelayMinutes, a.cfg.Memory.DreamIntervalHours
}

// SetMemoryDreamSettings updates Dream's schedule. Takes effect from the
// scheduler's next check onward (see runDreamScheduler's doc comment) — it
// does not restart an in-progress wait. For "apply right now" use
// RunDreamNow instead.
func (a *App) SetMemoryDreamSettings(enabled bool, initialDelayMinutes, intervalHours int) error {
	if initialDelayMinutes < 1 || initialDelayMinutes > 1440 {
		return fmt.Errorf("initial delay must be between 1 and 1440 minutes")
	}
	if intervalHours < 1 || intervalHours > 720 {
		return fmt.Errorf("interval must be between 1 and 720 hours")
	}

	a.cfgMu.Lock()
	a.cfg.Memory.DreamEnabled = enabled
	a.cfg.Memory.DreamInitialDelayMinutes = initialDelayMinutes
	a.cfg.Memory.DreamIntervalHours = intervalHours
	err := config.Save(a.cfg)
	a.cfgMu.Unlock()
	if err != nil {
		return err
	}
	logx.Printf("Dream settings updated: enabled=%v initial_delay=%dm interval=%dh", enabled, initialDelayMinutes, intervalHours)
	return nil
}

// RunDreamNow triggers an immediate Dream pass (Settings tab's manual "run
// now" button) — bypasses the scheduler's dreamThreshold, see
// memory.Store.RunDreamNow's doc comment. Independent of DreamEnabled: a
// disabled schedule only means "don't run automatically," not "the user can
// never trigger it by hand."
func (a *App) RunDreamNow(ctx context.Context) (before, after int, ran bool, err error) {
	a.storeMu.RLock()
	store := a.store
	a.storeMu.RUnlock()
	if store == nil {
		return 0, 0, false, fmt.Errorf("memory store not initialized")
	}
	before, after, ran, err = store.RunDreamNow(ctx)
	if ran {
		a.notifyMemoryNotes()
	}
	return before, after, ran, err
}

// mergeMemoriesLLM sends two memory contents to the active provider and returns
// a single merged memory. Used as the Store's ConsolidationFunc.
func (a *App) mergeMemoriesLLM(ctx context.Context, content1, content2 string) (string, error) {
	msgs := []api.Message{
		api.NewTextMessage("system",
			"You are a memory consolidation assistant. Given two similar memory entries, "+
				"create ONE concise memory that preserves all important information from both. "+
				"Output ONLY the merged memory text — no explanations, no labels, no prefixes."),
		api.NewTextMessage("user",
			fmt.Sprintf("Memory 1: %s\n\nMemory 2: %s\n\nMerge into one memory:", content1, content2)),
	}
	reply := a.callLLM(ctx, msgs, categoryConsolidation)
	if isLLMErrorReply(reply) {
		return "", fmt.Errorf("merge LLM call: %s", reply)
	}
	return strings.TrimSpace(reply), nil
}

const dreamSystemPrompt = `You find duplicates in a numbered list of short facts about a user. Memo keeps the list; you only point out lines that say the same thing twice.

For each group of lines that state the SAME fact, write one line in exactly this form:
<line numbers separated by commas> => <one sentence that keeps every detail of all of them>

Rules:
- Merge only lines that say the same thing; one of them may carry an extra detail. Lines about the same subject that say different things are not duplicates.
- Lines that disagree (another city, number, date or name) are not duplicates. Never choose between them, leave them out.
- Keep every name, number and date exactly as it is written. Never add, guess, translate or drop anything.
- Do not write lines that have no duplicate. They stay as they are.
- After the last line write END. If there are no duplicates at all, answer only NONE.

Example list:
1. User's dog is named Zeytin
2. User lives in Ankara
3. User has a golden retriever called Zeytin
4. User walks Zeytin every morning
Example answer:
1,3 => User has a golden retriever named Zeytin
END`

// dreamPinnedFactsLLM asks the active model which of facts repeat each other
// (memory.DreamFunc). The store checks every proposal and changes nothing the
// model does not name — see internal/memory/dream.go.
//
// Routes through a.callLLM (Orchestra → external provider → local model),
// not a.providerRouter directly — a local-only setup with no external
// provider configured gets a nil router, so bypassing callLLM would mean
// this silently never runs (see extractAndPinFacts' doc comment and
// AGENTS.md's Memory / Vector Store notes for the same anti-pattern found
// and fixed twice before). mergeMemoriesLLM above used to have this exact
// bug too — fixed the same way.
func (a *App) dreamPinnedFactsLLM(ctx context.Context, facts []string) ([]memory.DreamMerge, error) {
	var sb strings.Builder
	for i, f := range facts {
		fmt.Fprintf(&sb, "%d. %s\n", i+1, strings.Join(strings.Fields(f), " "))
	}

	msgs := []api.Message{
		api.NewTextMessage("system", dreamSystemPrompt),
		api.NewTextMessage("user", sb.String()),
	}
	reply := a.callLLM(ctx, msgs, categoryDream)
	if isLLMErrorReply(reply) {
		return nil, fmt.Errorf("dream LLM call: %s", reply)
	}
	return memory.ParseDreamReply(reply, len(facts))
}

// SetMemoryEnabled preserves a manual embedding stop across memory toggles.
func (a *App) SetMemoryEnabled(enabled bool) error {
	a.cfgMu.Lock()
	a.cfg.Memory.MemoryEnabled = enabled
	if !enabled && a.embeddingCancel != nil {
		a.embeddingCancel()
	}
	err := config.Save(a.cfg)
	a.cfgMu.Unlock()
	if !enabled && a.llamaEmbedServer != nil {
		a.embeddingMu.Lock()
		stopErr := a.stopEmbeddingLocked()
		a.embeddingMu.Unlock()
		return errors.Join(err, stopErr)
	}
	if err == nil && enabled && a.llamaEmbedServer != nil {
		goRecover("startupEmbeddingModel", a.startupEmbeddingModel)
	}
	return err
}

// SaveExplicitMemory saves a user-provided memory entry.
func (a *App) SaveExplicitMemory(content, tags string) error {
	return a.saveExplicitIn(memory.AllProjects, content, tags)
}

func (a *App) saveExplicitIn(sc memory.Scope, content, tags string) error {
	if err := a.withStore(func(ctx context.Context, st *memory.Store) error {
		return st.SaveExplicit(ctx, sc, content, tags)
	}); err != nil {
		return err
	}
	a.notifyMemoryNotes()
	return nil
}

// SaveExplicitMemoryInChat saves what a person typed behind /remember into the
// memory the chat reads: a project chat's own, the general one otherwise.
// project is the project's folder name, "" for general memory. It saves
// nothing (memory.ErrMemoryOff, memory.ErrNoProject) when the chat could never
// use the fact.
func (a *App) SaveExplicitMemoryInChat(chatID, content, tags string) (project string, err error) {
	if !a.GetMemoryEnabled() {
		return "", memory.ErrMemoryOff
	}
	sc, usable := a.memoryScopeForChat(chatID)
	if !usable {
		return "", memory.ErrNoProject
	}
	return a.memoryProjectName(chatID, sc), a.saveExplicitIn(sc.InChat(chatID), content, tags)
}

// memoryProjectName is the folder name of the project a chat's memory belongs
// to, "" for the general memory.
func (a *App) memoryProjectName(chatID string, sc memory.Scope) string {
	sm := a.getSessionManager()
	if !sc.InProject() || sm == nil {
		return ""
	}
	return filepath.Base(sm.GetProjectPath(chatID))
}

// DeleteMemoriesByIDs is the Settings > Memory tab's checkbox-based bulk
// delete — exact uuids, works for both pinned facts and conversation-history
// rows, restorable for memory.DeletedKeepDays (see Store.DeleteByUUIDs).
func (a *App) DeleteMemoriesByIDs(ids []string) (n int, err error) {
	err = a.withStore(func(ctx context.Context, st *memory.Store) error {
		n, err = st.DeleteByUUIDs(ctx, ids)
		return err
	})
	if n > 0 {
		// Not only ids: an answer may hold the older words that one of them replaced.
		a.dropDeletedMemoryTexts()
		a.notifyMemoryNotes()
	}
	return n, err
}

// ListConversationMemories returns a page of non-pinned memories for the
// Settings > Memory tab's browsable conversation-history list.
func (a *App) ListConversationMemories(limit, offset int) ([]memory.MemoryResult, int, error) {
	a.storeMu.RLock()
	defer a.storeMu.RUnlock()
	if a.store == nil {
		return nil, 0, nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	out, total, err := a.store.ListConversationMemories(ctx, limit, offset)
	return a.nameProjects(out), total, err
}

// UpdatePinnedFact rewrites a pinned fact's content, from the Settings >
// Memory tab's inline edit: the new text takes the old one's place in one
// step (Store.ReplacePinned), and the old text stays under "Recently
// deleted". oldID must be the pinned fact's own uuid (from GetKnownFacts),
// not a pattern.
//
// A fact that is in the memory notes is edited there instead — in its
// note, keeping its place, id and row — and the store follows the note.
func (a *App) UpdatePinnedFact(oldID, content, tags string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	if mdID := a.pinnedMDID(ctx, oldID); mdID != "" {
		if m := a.memoryNotes(); m != nil {
			if _, err := m.EditEntry(ctx, mdID, content); err == nil {
				return nil
			} else if !errors.Is(err, mdmirror.ErrNotInNotes) && !errors.Is(err, mdmirror.ErrNotReady) {
				return err
			}
		}
	}
	a.storeMu.Lock()
	defer a.storeMu.Unlock()
	if a.store == nil {
		return fmt.Errorf("memory store not initialized")
	}
	defer a.notifyMemoryNotes()
	_, err := a.store.ReplacePinned(ctx, memory.AllProjects, oldID, content, tags, true)
	return err
}

// ExportMemories exports all memories as JSON bytes.
func (a *App) ExportMemories() ([]byte, error) {
	a.storeMu.RLock()
	defer a.storeMu.RUnlock()
	if a.store == nil {
		return nil, fmt.Errorf("memory store not initialized")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	return a.store.Export(ctx)
}

// ImportMemories adds the memories of an exported file (Store.Import).
func (a *App) ImportMemories(data []byte) (res memory.ImportResult, err error) {
	a.storeMu.RLock()
	defer a.storeMu.RUnlock()
	if a.store == nil {
		return res, fmt.Errorf("memory store not initialized")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
	defer cancel()
	res, err = a.store.Import(ctx, data)
	if res.Added > 0 {
		a.notifyMemoryNotes()
	}
	return res, err
}

func (a *App) GetMemoryStats() models.MemoryStats {
	a.storeMu.RLock()
	defer a.storeMu.RUnlock()
	if a.store == nil {
		return models.MemoryStats{}
	}
	return a.store.Stats()
}

func (a *App) FilteredMemorySearch(query string, topK int, since string, tag string) []memory.MemoryResult {
	a.storeMu.RLock()
	defer a.storeMu.RUnlock()
	if a.store == nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	var sinceTime time.Time
	if since != "" {
		if t, err := time.Parse(time.RFC3339, since); err == nil {
			sinceTime = t
		}
	}
	results, err := a.store.FilteredSearch(ctx, memory.AllProjects, query, topK, a.cfg.Memory.MinSimilarity, sinceTime, tag)
	if err != nil {
		logx.Printf("MEMORY: filtered search: %v", err)
		return nil
	}
	return results
}

// CheckEmbeddingHealth tests if the embedding API is reachable and working.
func (a *App) CheckEmbeddingHealth(ctx context.Context) map[string]interface{} {
	result := map[string]interface{}{
		"ok":    false,
		"error": "",
		"count": 0,
	}

	a.storeMu.RLock()
	defer a.storeMu.RUnlock()

	if a.store == nil {
		result["error"] = "memory store not initialized"
		return result
	}

	result["count"] = a.store.Count()

	a.clientMu.RLock()
	client := a.client
	if a.embeddingClient != nil {
		client = a.embeddingClient
	}
	a.clientMu.RUnlock()

	ectx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()

	_, err := client.CreateEmbedding(ectx, a.cfg.API.EmbeddingModel, "test")
	if err != nil {
		result["error"] = err.Error()
		logx.Printf("EMBEDDING HEALTH CHECK FAILED: %v", err)
		return result
	}

	result["ok"] = true
	logx.Printf("Embedding health: OK (model=%s, memories=%d)", a.cfg.API.EmbeddingModel, a.store.Count())
	return result
}

// pinnedMDID is the notes id of the pinned fact with uuid, "" when it has
// none (not exported yet, or not pinned).
func (a *App) pinnedMDID(ctx context.Context, uuid string) string {
	a.storeMu.RLock()
	defer a.storeMu.RUnlock()
	if a.store == nil {
		return ""
	}
	rows, err := a.store.ListPinned(ctx, memory.AllProjects)
	if err != nil {
		return ""
	}
	for _, r := range rows {
		if r.UUID == uuid {
			return r.MDID
		}
	}
	return ""
}
