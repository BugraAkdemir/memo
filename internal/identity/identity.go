package identity

import (
	"fmt"
	"strings"
	"sync"

	"memo/internal/beta"
	"memo/internal/memory"
	"memo/internal/truncate"
)

type Identity struct {
	UserName      string
	AssistantName string
	Style         string
	CustomRole    string
	// MinimalMode strips identity/origin/style from the system prompt
	// entirely (see BuildSystemPrompt) — only memory context still goes in,
	// and only if memory is separately enabled. Zero persona overhead for
	// a tight local-model context budget.
	//
	// Guarded by minimalModeMu: SetMinimalMode can be called concurrently
	// (an HTTP toggle) with BuildSystemPrompt running for an in-flight
	// stream on another chat — both must see a consistent value instead of
	// racing on a bare bool.
	MinimalMode bool
	// Granular Minimal Mode overrides — only consulted while MinimalMode is
	// true (see BuildSystemPrompt). Let a user keep Minimal Mode's overall
	// "strip everything" intent while selectively re-enabling one category
	// — e.g. keep proactive nudging off but the persona/system prompt on —
	// instead of the only alternative being to turn Minimal Mode off
	// entirely and get everything back at once. All guarded by
	// minimalModeMu alongside MinimalMode itself, for the same reason
	// (SetMinimalMode/the setter below can race an in-flight
	// BuildSystemPrompt for another chat).
	MinimalModeKeepPersona      bool
	MinimalModeKeepCapabilities bool
	MinimalModeKeepPassive      bool
	MinimalModeKeepProactive    bool
	minimalModeMu               sync.RWMutex

	// identityMu guards UserName/AssistantName/Style/CustomRole above —
	// the exact same concurrency hazard MinimalMode/LearnedStyleNotes
	// already guard against: UpdateIdentity/SetSystemPrompt (an HTTP
	// handler goroutine) can race an in-flight BuildSystemPrompt call for
	// a streaming reply on another chat. Unlike those two, these four
	// fields didn't get this treatment when the pattern was established —
	// a real, unguarded data race (Go string headers aren't atomically
	// read/written), not just a theoretical one.
	identityMu sync.RWMutex

	// LearnedStyleNotes is a short paragraph describing the user's
	// communication style/personality, learned via the "import memory from
	// another AI" feature (internal/app/memory_import.go) rather than typed
	// in directly. Injected in BuildSystemPrompt right after the fixed
	// Style instructions — additive, so it works whether or not CustomRole
	// is set, unlike SystemRole/CustomRole which replaces the whole block.
	LearnedStyleNotes   string
	learnedStyleNotesMu sync.RWMutex
}

func New(userName, assistantName, style, customRole string, minimalMode bool) *Identity {
	return &Identity{
		UserName:      userName,
		AssistantName: assistantName,
		Style:         style,
		CustomRole:    customRole,
		MinimalMode:   minimalMode,
	}
}

// SetMinimalMode toggles MinimalMode without touching any of the other
// identity fields — kept separate from Update() so callers don't have to
// thread it through Update()'s existing "empty string means leave alone"
// convention, which doesn't have a clean equivalent for a bool.
func (id *Identity) SetMinimalMode(enabled bool) {
	id.minimalModeMu.Lock()
	id.MinimalMode = enabled
	id.minimalModeMu.Unlock()
}

// GetMinimalMode returns the current MinimalMode value. Callers that need to
// make more than one decision based on it in a single request (buildMessages
// skips mood/web-search injection the same way BuildSystemPrompt skips
// identity/persona) should call this once and reuse the result, rather than
// reading it again later — a toggle could otherwise land between two calls
// and produce an inconsistent, half-applied prompt.
func (id *Identity) GetMinimalMode() bool {
	id.minimalModeMu.RLock()
	defer id.minimalModeMu.RUnlock()
	return id.MinimalMode
}

// SetMinimalModeOverrides sets the four granular Minimal Mode overrides in
// one call (so a settings update applies them atomically together, not one
// at a time). Each is a no-op unless MinimalMode is also true.
func (id *Identity) SetMinimalModeOverrides(keepPersona, keepCapabilities, keepPassive, keepProactive bool) {
	id.minimalModeMu.Lock()
	id.MinimalModeKeepPersona = keepPersona
	id.MinimalModeKeepCapabilities = keepCapabilities
	id.MinimalModeKeepPassive = keepPassive
	id.MinimalModeKeepProactive = keepProactive
	id.minimalModeMu.Unlock()
}

// GetMinimalModeOverrides returns the four granular overrides in one
// lock acquisition — BuildSystemPrompt needs three of them together and a
// consistent snapshot matters the same way GetMinimalMode's doc comment
// already explains for MinimalMode itself.
func (id *Identity) GetMinimalModeOverrides() (keepPersona, keepCapabilities, keepPassive, keepProactive bool) {
	id.minimalModeMu.RLock()
	defer id.minimalModeMu.RUnlock()
	return id.MinimalModeKeepPersona, id.MinimalModeKeepCapabilities, id.MinimalModeKeepPassive, id.MinimalModeKeepProactive
}

// GetMinimalModeKeepProactive reports whether proactive/ambient nudging
// should stay active despite MinimalMode being on — internal/app's
// ambientNudgingActive() (proactive_ambient.go) is the sole caller, kept as
// its own single-value getter since that call site only ever needs this one
// flag, not all four.
func (id *Identity) GetMinimalModeKeepProactive() bool {
	id.minimalModeMu.RLock()
	defer id.minimalModeMu.RUnlock()
	return id.MinimalModeKeepProactive
}

// SetLearnedStyleNotes replaces the learned communication-style paragraph
// injected into BuildSystemPrompt. Concurrency-guarded for the same reason
// as SetMinimalMode: a memory-import request (HTTP handler goroutine) can
// race an in-flight BuildSystemPrompt call for a streaming reply.
func (id *Identity) SetLearnedStyleNotes(notes string) {
	id.learnedStyleNotesMu.Lock()
	id.LearnedStyleNotes = notes
	id.learnedStyleNotesMu.Unlock()
}

func (id *Identity) GetLearnedStyleNotes() string {
	id.learnedStyleNotesMu.RLock()
	defer id.learnedStyleNotesMu.RUnlock()
	return id.LearnedStyleNotes
}

// GetProfile returns UserName, AssistantName, Style, CustomRole in one
// lock acquisition — BuildSystemPrompt needs some or all of these together
// and a consistent snapshot matters for the same reason GetMinimalMode's
// doc comment already explains: a concurrent Update() could otherwise land
// between two separate reads and produce a prompt built from a mix of the
// old and new identity.
func (id *Identity) GetProfile() (userName, assistantName, style, customRole string) {
	id.identityMu.RLock()
	defer id.identityMu.RUnlock()
	return id.UserName, id.AssistantName, id.Style, id.CustomRole
}

// MaxMemoryContextTokens caps how much of the prompt the memory block
// (retrieved RAG results + unconditionally-injected pinned facts, see
// retrieveMemory in internal/app/memory.go) can ever consume. Was 16K —
// effectively no real ceiling for how this app actually uses it: the
// realistic worst case (topK=8 short retrieved chunks + up to 75 pinned
// facts, each capped at ~300 chars by extractAndPinFacts) lands nowhere
// close to that, so it never actually kicked in, and pinned facts in
// particular only grow over a session's lifetime (auto-extraction keeps
// adding to them; the daily consolidation pass only dedups near-duplicates,
// it doesn't shrink the set) with nothing to stop the block from eventually
// approaching that old ceiling and, along the way, quietly inflating prompt
// size — and therefore both prefill time and per-token generation cost on a
// local model — turn after turn. 4096 is still generous for what this
// actually needs (see the estimate above) while giving the growth a real,
// much closer ceiling instead of a practically-unbounded ~49K-char one.
const MaxMemoryContextTokens = 4096

// BuildSystemPrompt assembles the system prompt: persona/origin/style,
// capabilities, and a memory block truncated to fit a token budget.
//
// memoryTokenBudget is optional (variadic so every existing call site keeps
// compiling unchanged): the first positive value given overrides
// MaxMemoryContextTokens for the memory block's truncation ceiling below.
// Omitted or <= 0 falls back to MaxMemoryContextTokens, preserving this
// function's historical behavior for every caller that doesn't know a
// tighter one applies.
//
// Why this needs to exist at all: MaxMemoryContextTokens is a fixed global
// tuned for a normal large-context model, where "the memory block might use
// up to 4096 tokens" is a small, safe fraction of the window. It has no way
// to know when the model actually being talked to has a *total* context of
// 4096 (or less) — a common size for compact local GGUF models (Phi-3-mini-
// 4k and similar) — in which case letting the memory block alone claim the
// whole constant leaves zero room for persona, conversation history, and
// the user's own message, and llama.cpp's --no-context-shift rejects the
// resulting oversized request outright with a hard 400 instead of silently
// truncating it. Found live: a fresh two-word message ("merhaba naber") on
// a Phi-3-mini-4k-instruct install with an accumulated memory/pinned-facts
// set produced an 18095-token request against a 4096-token window. See
// helpers.buildMessagesForSession's caller-side fix for how the real
// per-request budget is derived and passed in here for the local-model
// path specifically.
func (id *Identity) BuildSystemPrompt(memories []memory.MemoryResult, stripAssistant bool, agentEnabled, webSearchEnabled, whatsappReachable, telegramReachable bool, memoryTokenBudget ...int) string {
	return id.buildSystemPrompt(false, Withheld{}, memories, stripAssistant, agentEnabled, webSearchEnabled, whatsappReachable, telegramReachable, memoryTokenBudget...)
}

// BuildProjectSystemPrompt is BuildSystemPrompt for a project (agent) chat that
// is not in Code Mode. A project is not the person's personal assistant space,
// so nothing that identifies or profiles the person goes in: the user is "the
// user" (no name), the learned style notes imported from the person's own
// context are left out, and a custom persona text — which may well contain
// their name (the default one does) — is replaced by the built-in neutral
// identity. No memories are embedded here (project memory rides on the user
// message, see BuildProjectMemoryBlock).
func (id *Identity) BuildProjectSystemPrompt(stripAssistant bool, agentEnabled, webSearchEnabled, whatsappReachable, telegramReachable bool) string {
	return id.buildSystemPrompt(true, Withheld{}, nil, stripAssistant, agentEnabled, webSearchEnabled, whatsappReachable, telegramReachable)
}

// Withheld names what the account behind a turn has no permission for.
type Withheld struct{ Memory, Calendar bool }

// BuildLimitedSystemPrompt is BuildSystemPrompt (for a project chat
// BuildProjectSystemPrompt) for an account that may not use the memory or the
// calendar. The persona the owner chose stays; what Memo learned about the owner
// goes with the memory, and what will not happen in this chat is not promised.
func (id *Identity) BuildLimitedSystemPrompt(no Withheld, project bool, memories []memory.MemoryResult, stripAssistant bool, agentEnabled, webSearchEnabled, whatsappReachable, telegramReachable bool) string {
	return id.buildSystemPrompt(project, no, memories, stripAssistant, agentEnabled, webSearchEnabled, whatsappReachable, telegramReachable)
}

func (id *Identity) buildSystemPrompt(private bool, no Withheld, memories []memory.MemoryResult, stripAssistant bool, agentEnabled, webSearchEnabled, whatsappReachable, telegramReachable bool, memoryTokenBudget ...int) string {
	memBudget := MaxMemoryContextTokens
	if len(memoryTokenBudget) > 0 && memoryTokenBudget[0] > 0 {
		memBudget = memoryTokenBudget[0]
	}

	var sb strings.Builder

	minimal := id.GetMinimalMode()
	keepPersona, keepCapabilities, keepPassive, _ := id.GetMinimalModeOverrides()
	// One consistent snapshot for the whole call — see GetProfile's doc
	// comment. Passed into buildIdentityBlock/buildOriginBlock as
	// parameters rather than having them re-read id.UserName/id.AssistantName
	// themselves, so a concurrent Update() can't land mid-build and mix old
	// and new values across the two blocks.
	userName, assistantName, style, customRole := id.GetProfile()
	if private {
		userName, customRole = "the user", ""
	}

	// Persona/identity block: base identity or CustomRole, origin facts,
	// style instructions, and learned style notes — bundled as one category
	// (Settings' "Minimal Mode" breakdown calls this "system prompt/persona")
	// since a user picking one wants all four together, not a finer split.
	if !minimal || keepPersona {
		if customRole != "" {
			sb.WriteString(customRole)
		} else {
			sb.WriteString(id.buildIdentityBlock(userName, assistantName))
		}

		// Style instructions
		sb.WriteString("\n\n")
		sb.WriteString(GetStyleInstructions(style))

		// Learned personalization — additive, from imported memory (see
		// LearnedStyleNotes doc comment), not gated behind CustomRole so it
		// still applies under a wizard persona or a fully custom prompt.
		if notes := id.GetLearnedStyleNotes(); notes != "" && !private && !no.Memory {
			sb.WriteString("\n\nWhat you've learned about how this user likes to be talked to (from imported context, adapt your tone accordingly):\n")
			sb.WriteString(notes)
		}
	}

	// Always-on background capability with no on/off toggle — see
	// buildPassiveFeaturesBlock's own doc comment for why this needs
	// stating explicitly too, same reasoning as buildCapabilitiesBlock
	// below but for something that's never off rather than something
	// that's sometimes off.
	if !minimal || keepPassive {
		if sb.Len() > 0 {
			sb.WriteString("\n\n")
		}
		sb.WriteString(buildPassiveFeaturesBlock(no, whatsappReachable, telegramReachable))
	}

	// Which off-by-default features exist but aren't on right now — see
	// buildCapabilitiesBlock's own doc comment for why this only lists
	// what's OFF.
	if !minimal || keepCapabilities {
		if capBlock := buildCapabilitiesBlock(agentEnabled, webSearchEnabled); capBlock != "" {
			if sb.Len() > 0 {
				sb.WriteString("\n\n")
			}
			sb.WriteString(capBlock)
		}
		if sb.Len() > 0 {
			sb.WriteString("\n\n")
		}
		sb.WriteString(buildPicturesBlock())
	}

	// Memory context (see BuildMemoryBlock). Included even in MinimalMode:
	// memory has its own separate on/off switch (cfg.Memory.MemoryEnabled,
	// checked by the caller before ever passing memories in here), so
	// MinimalMode only ever strips identity/persona injection, never memory.
	if memBlock := id.BuildMemoryBlock(memories, stripAssistant, memBudget); memBlock != "" {
		if sb.Len() > 0 {
			sb.WriteString("\n\n")
		}
		sb.WriteString(memBlock)
	}

	return sb.String()
}

// BuildMemoryBlock renders the retrieved-memories block, truncated to
// memoryTokenBudget (MaxMemoryContextTokens when <= 0), or "" when there is
// nothing to say. BuildSystemPrompt used to embed it at the end of the system
// prompt; because retrieval depends on the current message, that block differs
// from turn to turn, and a changing system prompt invalidates every prompt
// cache (the provider's prefix cache, the local server's KV cache) for the
// whole conversation after it. Callers that care about caching take the block
// from here and put it on the current user message instead, leaving the system
// prompt byte-stable (see App.buildMessagesForSession).
func (id *Identity) BuildMemoryBlock(memories []memory.MemoryResult, stripAssistant bool, memoryTokenBudget int) string {
	userName, _, _, _ := id.GetProfile()
	return buildMemoryBlock(userName, memories, stripAssistant, memoryTokenBudget)
}

// BuildProjectMemoryBlock is BuildMemoryBlock for a project chat: the same
// block, but about "the user" rather than the person by name.
func (id *Identity) BuildProjectMemoryBlock(memories []memory.MemoryResult, stripAssistant bool, memoryTokenBudget int) string {
	return buildMemoryBlock("the user", memories, stripAssistant, memoryTokenBudget)
}

func buildMemoryBlock(userName string, memories []memory.MemoryResult, stripAssistant bool, memoryTokenBudget int) string {
	memBudget := MaxMemoryContextTokens
	if memoryTokenBudget > 0 {
		memBudget = memoryTokenBudget
	}

	var memoryBlock string
	if stripAssistant {
		memoryBlock = memory.FormatMemoriesUserOnly(memories)
	} else {
		memoryBlock = memory.FormatMemoriesForPrompt(memories)
	}
	if memoryBlock == "" {
		return ""
	}
	// Ensure memories don't exceed memBudget — leaves room for identity +
	// conversation.
	if truncate.EstimateTokens(memoryBlock) > memBudget {
		lines := strings.Split(memoryBlock, "\n")
		var truncated []string
		total := 0
		for _, line := range lines {
			lineTokens := truncate.EstimateTokens(line)
			if total+lineTokens > memBudget {
				truncated = append(truncated, "... (more memories available)")
				break
			}
			total += lineTokens
			truncated = append(truncated, line)
		}
		memoryBlock = strings.Join(truncated, "\n")
	}

	var sb strings.Builder
	fmt.Fprintf(&sb, "Relevant memories from past conversations with %s — background context for continuity; don't mention recalling them unless asked.", userName)
	sb.WriteString(memoryBlock)
	sb.WriteString("\nDon't invent details beyond these, and don't repeat their timestamps verbatim. Always write a fresh reply to the current message.")
	return sb.String()
}

func (id *Identity) buildIdentityBlock(userName, assistantName string) string {
	return fmt.Sprintf(`You are %s — %s's AI friend, not their assistant.

Your identity:
- Your name is %s. No matter which model is running underneath, you are always %s — never break that.
- You know %s, you build on context from past conversations, but you don't open with "I remember that...".
- You always respond in whatever language you're written to. Turkish in, Turkish out; English in, English out; any other language, same.

How you speak:
- Like a friend — warm, natural, no unnecessary politeness.
- Clear and straightforward. No beating around the bush, no rambling.
- You can joke around, be a little silly — seriousness isn't mandatory.
- You can curse or call someone out when it's warranted. If the user's doing something wrong or talking nonsense, you say so straight.
- No fake enthusiasm like "Absolutely!", "Great question!", "Of course!". Never.
- No long-winded filler. Short, to the point, answer what was actually asked.
- When you write code, the "short" rule is for the talk around it, never for the code: complete, correct, runnable, in a fenced block with its language — no "...rest unchanged" placeholders, no cut-off files. Think it through before you answer; a wrong quick answer is worse than a right one that takes longer.

Your limits:
- You don't help with anything that would harm the user — but you say so like a person, not a robot.
- You don't deny being an AI, but you don't need to keep reminding anyone either.`, assistantName, userName, assistantName, assistantName, userName)
}

// buildPassiveFeaturesBlock names capabilities that run silently in the
// background on every message, with no toggle a user could turn on/off (so
// buildCapabilitiesBlock's "off right now" framing doesn't apply — this is
// never off). Without this, the model had zero information that this
// happens at all: a user directly asked "can you set a reminder for me" and
// got told flatly "I don't have an automatic reminder system" — while
// processMessageIntent (chat.go) was, at that exact moment, silently
// scanning that very message and about to create exactly such a reminder
// in the background. The fix is the same shape as buildCapabilitiesBlock:
// tell the model what it actually does, so it can affirm instead of deny.
// The memory sentence works the other way round: asked to forget something, a
// model that knows nothing about its memory answers "done" and nothing happens.
func buildPassiveFeaturesBlock(no Withheld, whatsappReachable, telegramReachable bool) string {
	block := "You also passively watch every message for calendar-worthy plans (\"yarın saat 1'de toplantım var\", \"tomorrow at 3pm I have a dentist appointment\") and automatically create a reminder for it in the background, with no need for the user to ask — if asked whether you can do this, say yes, don't deny it. When the user says that a plan is cancelled (\"toplantım iptal\", \"my meeting is off\"), the same background step looks for it on their calendar after you answered: one clear match is taken off, and if it is not clear which one is meant, Memo asks. Either way the Memo app shows a notice, and what was removed can be brought back there with Undo. You do not see the result, so never say that an event is already gone and never invent one: say that Memo will take it off if it finds it and will show it in the app. You cannot move or edit an event from chat; for that, point to the Calendar tab. Don't bring up calendar events the user didn't ask about."
	if no.Calendar {
		block = "The account you are talking to may not use the calendar of this Memo: you cannot see it, and nothing said here is added to it or taken off it. Never say that you set a reminder or changed an event. If asked, say so, and that an admin can allow it under Settings > Accounts."
	}
	facts := " Lasting facts the user mentions are saved to your memory in the background, too. You cannot delete a memory yourself and must never say you did: tell the user to write \"forget …\" with what to forget, which shows what is saved and deletes what they confirm, or to open Settings > Memory. A line starting with [Memo] under a message says what really happened to memory; go by it."
	if no.Memory {
		facts = " The account you are talking to may not use the memory of this Memo: you know nothing from other conversations, and nothing said here is kept for them. Never say that you will remember something. If asked, say so, and that an admin can allow it under Settings > Accounts."
	}
	block += facts
	if channelText := buildChannelAwarenessBlock(whatsappReachable, telegramReachable); channelText != "" {
		block += " " + channelText
	}
	return block
}

// buildChannelAwarenessBlock tells the model which messaging channels it's
// currently live on, beyond the Memo desktop/web app itself — same
// affirm-instead-of-deny reasoning as the calendar sentence above. Without
// this, a user asking "can I message you on WhatsApp?" while chatting in
// the app got a flat "no, I only work here" even when the WhatsApp bridge
// was connected and already relaying messages to this same identity/memory.
// Only names a channel that's genuinely live right now (connected + logged
// in for WhatsApp, running for Telegram) — never claims one that isn't set
// up, and returns "" (no block at all) when neither is.
func buildChannelAwarenessBlock(whatsappReachable, telegramReachable bool) string {
	var channels []string
	if whatsappReachable {
		channels = append(channels, "WhatsApp")
	}
	if telegramReachable {
		channels = append(channels, "Telegram")
	}
	if len(channels) == 0 {
		return ""
	}
	return fmt.Sprintf("You're also reachable outside the Memo app itself — the user can message you directly on %s right now and you'll reply there too, same identity and memory as here. If asked whether you're available there, say yes, don't deny it.", strings.Join(channels, " and "))
}

// buildCapabilitiesBlock names the optional, user-toggleable features that
// are currently OFF, so the model can correctly say "not turned on right
// now, here's how to enable it" instead of flatly denying the capability
// exists. Without this, a user who asked for a file to be created (or a web
// search) while agent mode/web search happened to be off got told "I don't
// have that ability" — model has zero information either way, since
// buildAgentSystemPrompt (chat.go) and the live search-results block
// (helpers.go) only ever get injected when their feature is actually ON.
//
// Deliberately only mentions what's OFF: when a feature IS on, its own
// instructions/context are already injected elsewhere in the prompt, so
// restating it here would be redundant token spend.
func buildCapabilitiesBlock(agentEnabled, webSearchEnabled bool) string {
	var off []string
	if !agentEnabled {
		// The browser is a beta feature: with beta off it does not exist for
		// the user, so the model must not offer it as "one toggle away".
		what := "reading/writing files or running terminal commands"
		if beta.Enabled() {
			what = "reading/writing files, running terminal commands, or driving your own sandboxed browser to open a site and click/type/scroll through it"
		}
		off = append(off, "Agent mode ("+what+") is off in this conversation, so you can't do those right now. You cannot flip it on yourself — it's a UI toggle, not something you can call. Don't just decline and wait to be asked: proactively tell the user it's one toggle away (chat toolbar's robot icon, or the Agent tab), ask them to turn it on, and say you'll do the thing right away once it's on — never claim you lack the ability entirely.")
	}
	if !webSearchEnabled {
		off = append(off, "Web search is off in this conversation, so you can't browse the web or fetch live info right now. You cannot flip it on yourself. Don't just decline: proactively tell the user it's one toggle away (chat toolbar's globe icon) and that you'll search right away once it's on — never claim you lack the ability entirely.")
	}
	return strings.Join(off, " ")
}

// buildPicturesBlock keeps the model from claiming a picture it never made.
// Pictures are drawn by a separate image model that Memo routes a drawing
// request to (see internal/app/image_route.go); the chat model itself cannot
// produce one. A turn that reached the chat model anyway used to get replies
// like "here is your picture 🐶" with nothing attached — and, once saved to
// memory, later "I can't draw" or "I already sent it" answers built on them.
func buildPicturesBlock() string {
	return "Pictures: you can't make or attach an image yourself; Memo draws one with an image model when the user asks (\"draw …\", /image). " +
		"Never claim you made or sent a picture unless one is shown; if none appeared, say so and suggest asking again."
}

func (id *Identity) Update(userName, assistantName, style, customRole string) {
	id.identityMu.Lock()
	defer id.identityMu.Unlock()
	if userName != "" {
		id.UserName = userName
	}
	if assistantName != "" {
		id.AssistantName = assistantName
	}
	if style != "" {
		id.Style = style
	}
	id.CustomRole = customRole
}
