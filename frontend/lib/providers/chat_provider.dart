import 'dart:async';
import 'dart:convert';

import 'package:dio/dio.dart';
import 'package:flutter/foundation.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:path/path.dart' as p;

import '../core/api_client.dart';
import '../models/stream_timing.dart';
import '../core/backend_url.dart';
import '../core/l10n.dart';
import '../models/agent.dart';
import '../models/agent_timeline.dart';
import '../models/browser_frame.dart';
import '../models/chat.dart';
import '../models/chat_turn.dart';
import '../models/token_usage.dart';
import 'agent_provider.dart';
import 'auth_gate_provider.dart';
import 'gate_guard.dart';
import 'models_provider.dart';
import 'provider_provider.dart';
import 'settings_provider.dart';
import 'quota_notice_provider.dart';
import '../core/friendly_error.dart';

/// Global API client instance. Reads the backend URL from SharedPreferences
/// so users can configure a custom address. Falls back to 127.0.0.1:8090.
///
/// Also seeds the client with whatever remote-access token was last learned
/// and persists any newly learned one — see MemoApiClient's
/// savedRemoteToken doc comment for why (BUG-L5).
const _remoteTokenPrefsKey = 'memo_remote_access_token';

final apiClientProvider = Provider<MemoApiClient>((ref) {
  final prefs = ref.read(prefsProvider);
  // On web the page is served by the very backend it must talk to, so the
  // effective URL is resolved through the page's own origin — a stale
  // saved localhost/127.0.0.1 value (from a previous localhost session) is
  // ignored when the page itself was loaded from a LAN address, which is
  // exactly the cross-origin/127.0.0.1 trap that produced a wall of CORS
  // errors. Desktop keeps its 127.0.0.1 default + explicit change-server.
  final saved = prefs.getString('memo_api_base_url') ?? '';
  final baseUrl = kIsWeb
      ? webBackendUrl(saved, Uri.base.origin)
      : configuredBackendUrl(saved);
  return MemoApiClient(
    baseUrl: baseUrl,
    savedRemoteToken: prefs.getString(_remoteTokenPrefsKey),
    onRemoteTokenLearned: (token) => prefs.setString(_remoteTokenPrefsKey, token),
  );
});

// Chat ids with a CLI-backed background stream currently in flight — polled
// for the chat sidebar's "processing" indicator. autoDispose: only worth
// polling while the sidebar (or anything else) is actually watching it.
final runningCLIChatsProvider = StreamProvider.autoDispose<Set<String>>((ref) async* {
  final api = ref.watch(apiClientProvider);
  while (true) {
    // BUG-ONB4: no click on a token-gated backend while the gate is up.
    if (authGateBlocked(ref.read(authGateProvider).valueOrNull)) {
      yield <String>{};
      await cancellablePause(ref, const Duration(seconds: 3));
      continue;
    }
    try {
      final ids = await api.getRunningCLIChats();
      yield ids.toSet();
    } catch (_) {
      yield <String>{};
    }
    await cancellablePause(ref, const Duration(seconds: 3));
  }
});

// Chat ids with an ordinary (non-CLI) stream currently in flight — the
// general-purpose counterpart to runningCLIChatsProvider above, for a chat
// generating from any source other than this exact tab watching it right
// now (a Self-Driving task worker, a WhatsApp/Telegram bridge reply,
// another browser tab/window on the same backend). Without this, someone
// running several chats in parallel has no way to tell which ones are
// still working short of clicking into each one — reported live by a user
// juggling multiple chats through Cline. Same poll cadence/gate-guard/
// silent-degrade shape as runningCLIChatsProvider; autoDispose since it's
// only worth polling while the sidebar is actually watching it.
final streamingChatsProvider = StreamProvider.autoDispose<Set<String>>((ref) async* {
  final api = ref.watch(apiClientProvider);
  while (true) {
    if (authGateBlocked(ref.read(authGateProvider).valueOrNull)) {
      yield <String>{};
      await cancellablePause(ref, const Duration(seconds: 3));
      continue;
    }
    try {
      final ids = await api.getStreamingChats();
      yield ids.toSet();
    } catch (_) {
      yield <String>{};
    }
    await cancellablePause(ref, const Duration(seconds: 2));
  }
});

/// The currently active chat's own CLI provider (empty string if it isn't
/// CLI-backed). Watched by chat_input.dart's "is there anywhere to send
/// this message" check — without this, a chat using ONLY a CLI provider
/// (no app-wide provider, no local model) looked like it had nowhere to
/// send to and blocked sending entirely.
final activeChatCLIProviderProvider = FutureProvider.autoDispose<String>((ref) async {
  final chatId = await ref.watch(activeChatIdProvider.future);
  if (chatId.isEmpty) return '';
  return ref.watch(apiClientProvider).getChatCLIProvider(chatId);
});

/// The currently active chat's own CLI working directory (empty if unset).
/// Shown next to the model picker so it's always visible which folder a CLI
/// provider is actually operating in.
final activeChatCLIWorkdirProvider = FutureProvider.autoDispose<String>((ref) async {
  final chatId = await ref.watch(activeChatIdProvider.future);
  if (chatId.isEmpty) return '';
  return ref.watch(apiClientProvider).getChatCLIWorkdir(chatId);
});

/// The currently active chat's CLI model override (empty = CLI's own
/// default). Drives the top bar's model picker while a chat is in CLI mode.
final activeChatCLIModelProvider = FutureProvider.autoDispose<String>((ref) async {
  final chatId = await ref.watch(activeChatIdProvider.future);
  if (chatId.isEmpty) return '';
  return ref.watch(apiClientProvider).getChatCLIModel(chatId);
});

/// Model ids the given CLI type can be switched to — see
/// MemoApiClient.getCLIModelOptions for why this can legitimately be empty.
final cliModelOptionsProvider =
    FutureProvider.autoDispose.family<List<String>, String>((ref, cliType) {
  return ref.watch(apiClientProvider).getCLIModelOptions(cliType);
});

/// Chat ids whose CLI job just finished while the user wasn't looking at
/// that chat — cleared once they open it. Notification-badge behavior for
/// the sidebar's CLI indicator (yapacam.md §2.5).
final cliJustFinishedChatsProvider =
    StateNotifierProvider<CLIJustFinishedNotifier, Set<String>>((ref) {
  return CLIJustFinishedNotifier(ref);
});

class CLIJustFinishedNotifier extends StateNotifier<Set<String>> {
  final Ref _ref;
  Set<String> _lastRunning = {};

  CLIJustFinishedNotifier(this._ref) : super({}) {
    _ref.listen(runningCLIChatsProvider, (previous, next) {
      final current = next.valueOrNull ?? {};
      final finished = _lastRunning.difference(current);
      if (finished.isNotEmpty) {
        final activeId = _ref.read(activeChatIdProvider).valueOrNull;
        state = {...state, ...finished}..remove(activeId);
      }
      _lastRunning = current;
    });
  }

  void markSeen(String chatId) {
    if (state.contains(chatId)) {
      state = {...state}..remove(chatId);
    }
  }
}

/// Chat ids whose ordinary stream just finished while the user wasn't
/// looking at that chat — cleared once they open it. streamingChatsProvider's
/// counterpart to cliJustFinishedChatsProvider above, same "was it running,
/// is it done now" transition logic.
final streamingJustFinishedChatsProvider =
    StateNotifierProvider<StreamingJustFinishedNotifier, Set<String>>((ref) {
  return StreamingJustFinishedNotifier(ref);
});

class StreamingJustFinishedNotifier extends StateNotifier<Set<String>> {
  final Ref _ref;
  Set<String> _lastStreaming = {};

  StreamingJustFinishedNotifier(this._ref) : super({}) {
    _ref.listen(streamingChatsProvider, (previous, next) {
      final current = next.valueOrNull ?? {};
      final finished = _lastStreaming.difference(current);
      if (finished.isNotEmpty) {
        final activeId = _ref.read(activeChatIdProvider).valueOrNull;
        state = {...state, ...finished}..remove(activeId);
      }
      _lastStreaming = current;
    });
  }

  void markSeen(String chatId) {
    if (state.contains(chatId)) {
      state = {...state}..remove(chatId);
    }
  }
}

// ─── Chat List ──────────────────────────────────────────────────

final chatListProvider =
    AsyncNotifierProvider<ChatListNotifier, List<ChatSession>>(
      ChatListNotifier.new,
    );

class ChatListNotifier extends AsyncNotifier<List<ChatSession>> {
  @override
  Future<List<ChatSession>> build() async {
    // BUG-ONB6: same shape as messagesProvider's BUG-ONB4 fix above — while
    // the auth gate is still up, listChats() 401s, and since this Notifier
    // only ever runs build() once (not a poll loop), that single failure
    // surfaced as a permanent "Bir şeyler ters gitti" on the sidebar/chat
    // screen's very first paint after connecting to a gated backend —
    // reported live against the RPi. Opening a new chat "fixed" it only
    // because createNew()/refresh() explicitly re-fetch after the gate had
    // already opened by then; on desktop, with no page-refresh escape
    // hatch, it stayed stuck forever. Mirrors messagesProvider: mount empty
    // while blocked, reload via chat_screen.dart's existing gate-transition
    // listener (a Notifier's build() can't reliably ref.watch a
    // StreamProvider — see that listener's own comment).
    if (authGateBlocked(ref.read(authGateProvider).valueOrNull)) return const [];
    final api = ref.read(apiClientProvider);
    return api.listChats();
  }

  Future<void> refresh() async {
    state = const AsyncLoading();
    state = await AsyncValue.guard(
      () => ref.read(apiClientProvider).listChats(),
    );
  }

  Future<String> createNew() async {
    final api = ref.read(apiClientProvider);
    final id = await api.newChat(reuseEmpty: true);
    await refresh();
    return id;
  }

  Future<void> delete(String id, {bool forgetMemories = false}) async {
    final api = ref.read(apiClientProvider);
    // The server stops what is running in a deleted chat; that is not an error
    // to report here.
    if (ref.read(activeChatIdProvider).valueOrNull == id) {
      ref.read(messagesProvider.notifier).detachStream();
    }
    await api.deleteChat(id, forgetMemories: forgetMemories);
    await refresh();
    // If the deleted chat was active, invalidate activeChatId so it reloads
    final activeId = ref.read(activeChatIdProvider).valueOrNull;
    if (activeId == id) {
      ref.invalidate(activeChatIdProvider);
    }
  }

  Future<void> rename(String id, String title) async {
    final api = ref.read(apiClientProvider);
    await api.renameChat(id, title);
    await refresh();
  }

  Future<void> setPinned(String id, bool pinned) async {
    try {
      await ref.read(apiClientProvider).pinChat(id, pinned);
      await refresh();
    } catch (e) {
      ref.read(errorMessageProvider.notifier).state =
          L10n.t('chat_pin_failed', {'e': FriendlyError.describeGeneric(e)});
    }
  }
}

/// The chats that were deleted on this screen a moment ago. They are not in the
/// list any more, but the server is only told when the time to undo is over. An
/// app that is closed in between keeps the chat.
final chatDeletionProvider =
    StateNotifierProvider<ChatDeletionNotifier, Set<String>>(
        (ref) => ChatDeletionNotifier(ref));

class ChatDeletionNotifier extends StateNotifier<Set<String>> {
  ChatDeletionNotifier(this._ref) : super(const {}) {
    // Somebody writes in a chat that is about to go: then it is not garbage.
    _ref.listen<bool>(isSendingProvider, (_, sending) {
      if (!sending || state.isEmpty || _ref.read(incognitoProvider)) return;
      keep(_ref.read(activeChatIdProvider).valueOrNull ?? '');
    });
  }

  /// How long "Undo" is offered. The server is told a second later, so that a
  /// tap on it always counts.
  static const undoTime = Duration(seconds: 6);

  final Ref _ref;
  Timer? _timer;

  /// The deleted chats of which Memo is to forget what it learned there, too.
  final _forget = <String>{};

  /// The deleted chat that was open, and the one that was opened instead.
  String? _left;
  String? _shown;

  Future<void> remove(String id, {bool forgetMemories = false}) async {
    state = {...state, id};
    if (forgetMemories) _forget.add(id);
    _timer?.cancel();
    _timer = Timer(undoTime + const Duration(seconds: 1), () => unawaited(_commit()));
    // What is on the screen in Incognito is not in this chat: leave it there.
    if (_ref.read(incognitoProvider) ||
        _ref.read(activeChatIdProvider).valueOrNull != id) {
      return;
    }
    final next = (_ref.read(chatListProvider).valueOrNull ?? const <ChatSession>[])
        .where((c) => !state.contains(c.id))
        .firstOrNull;
    // The only chat stays open; the server makes a new one when it goes.
    if (next == null) return;
    try {
      await _ref.read(activeChatIdProvider.notifier).switchTo(next.id);
    } catch (e) {
      debugPrint('chat: leaving a deleted chat failed: ${FriendlyError.describeGeneric(e)}');
      return;
    }
    if (!mounted) return;
    if (_left == null || _shown != id) _left = id;
    _shown = next.id;
  }

  /// Brings back what was deleted, and the chat that was open.
  Future<void> undo() async {
    if (!(_timer?.isActive ?? false)) return;
    _timer?.cancel();
    final left = _left;
    final stayed = _ref.read(activeChatIdProvider).valueOrNull == _shown;
    _left = _shown = null;
    _forget.clear();
    state = const {};
    if (left == null || !stayed || _ref.read(incognitoProvider)) return;
    try {
      await _ref.read(activeChatIdProvider.notifier).switchTo(left);
    } catch (e) {
      debugPrint('chat: reopening a chat failed: ${FriendlyError.describeGeneric(e)}');
    }
  }

  /// [id] is used again: it is not deleted.
  void keep(String id) {
    if (!state.contains(id)) return;
    _forget.remove(id);
    state = {...state}..remove(id);
    if (state.isEmpty) _timer?.cancel();
  }

  Future<void> _commit() async {
    _left = _shown = null;
    final list = _ref.read(chatListProvider.notifier);
    for (final id in state.toList()) {
      if (!mounted || !state.contains(id)) continue;
      try {
        await list.delete(id, forgetMemories: _forget.remove(id));
      } catch (e) {
        if (!mounted) return;
        _ref.read(errorMessageProvider.notifier).state =
            L10n.t('chat_delete_failed', {'e': FriendlyError.describeGeneric(e)});
      }
      // The list no longer has it, or it could not be deleted and comes back.
      if (mounted) state = {...state}..remove(id);
    }
  }

  @override
  void dispose() {
    _timer?.cancel();
    super.dispose();
  }
}

// ─── Active Chat ────────────────────────────────────────────────

final activeChatIdProvider =
    AsyncNotifierProvider<ActiveChatIdNotifier, String>(
      ActiveChatIdNotifier.new,
    );

class ActiveChatIdNotifier extends AsyncNotifier<String> {
  @override
  Future<String> build() async {
    // BUG-ONB6: see chatListProvider's identical comment just above.
    if (authGateBlocked(ref.read(authGateProvider).valueOrNull)) return '';
    return ref.read(apiClientProvider).getActiveChatId();
  }

  Future<void> switchTo(String id) async {
    ref.read(chatDeletionProvider.notifier).keep(id);
    // The chat that is open and answering stays as it is.
    if (state.valueOrNull == id && ref.read(isSendingProvider)) return;
    final api = ref.read(apiClientProvider);
    // The answer being written goes on without us and is saved in its chat.
    ref.read(messagesProvider.notifier).detachStream();
    await api.switchChat(id);
    state = AsyncData(id);
    ref.invalidate(messagesProvider);
  }
}

// ─── Streaming Content ──────────────────────────────────────────

/// Holds the currently streaming assistant content (token by token).
/// Resets to '' when streaming ends or on error.
final streamingContentProvider = StateProvider<String>((ref) => '');
final streamingModelRouteProvider = StateProvider<ModelRoute?>((ref) => null);

/// Holds the currently streaming thinking content (token by token).
final streamingThinkingProvider = StateProvider<String>((ref) => '');

/// Holds the agent events while streaming.
final streamingAgentEventsProvider = StateProvider<List<AgentEvent>>(
  (ref) => [],
);

/// The text the model is writing right now for its CURRENT step, as it
/// streams. A step that ends in tool calls turns out to have been narration
/// ("I'll check the config first"): the backend then sends a `narration` event
/// with the whole text, which lands in [streamingAgentEventsProvider] and
/// clears this. A step with no tools is the final answer, which arrives as the
/// ordinary content and replaces this.
final streamingNarrationProvider = StateProvider<String>((ref) => '');

/// True while the open chat works on an answer this client is not reading along
/// with: the chat was left and opened again, the connection broke, or another
/// device asked. The answer is loaded when it is done.
final chatWorkingProvider = StateProvider<bool>((ref) => false);

/// The open chat is answering, whether we read along or not.
final chatBusyProvider = Provider<bool>(
  (ref) => ref.watch(isSendingProvider) || ref.watch(chatWorkingProvider),
);

/// Transient pre-token status (e.g. 'web_search') shown in the typing indicator
/// while the backend works before the first content token arrives.
final streamingStatusProvider = StateProvider<String>((ref) => '');

final streamTimingProvider = StateProvider<StreamTiming?>((ref) => null);

/// Live token usage for the current/last turn (Claude-Code-style counter).
final tokenUsageProvider = StateProvider<TokenUsage?>((ref) => null);

/// The most recent live screenshot from a "browser_frame" SSE chunk — see
/// BrowserPane, which is the only consumer. No async/staleness guard needed
/// here (unlike an AsyncNotifier's _generation pattern): each frame is just
/// the latest value pushed, there's no earlier in-flight fetch a later one
/// could race against.
final browserFrameProvider = StateProvider<BrowserFrame?>((ref) => null);

/// Whether the agent's interactive browser session is currently open —
/// best-effort, derived from browser_navigate/browser_close tool events on
/// the same agent_event stream (see the SSE loop below), not a live poll of
/// backend state. Gates whether BrowserPane renders at all.
final browserSessionActiveProvider = StateProvider<bool>((ref) => false);

/// The URL of the page the agent's browser session last navigated to —
/// derived from browser_navigate's own tool_executing AgentEvent (Args.url)
/// rather than carried on BrowserFrame itself, since that event is already
/// flowing through the same stream. Shown as BrowserPane's header label.
final browserCurrentUrlProvider = StateProvider<String?>((ref) => null);

/// Extracts the `url` argument from a browser_navigate AgentEvent's `args`
/// — mirrors permission_dialog.dart's own String-vs-Map handling for the
/// same dynamic field (AgentEvent.args' doc comment explains why it can't
/// be a single concrete type).
String? _browserNavigateUrl(dynamic args) {
  try {
    if (args is String) {
      final decoded = json.decode(args);
      if (decoded is Map) return decoded['url'] as String?;
    } else if (args is Map) {
      return args['url'] as String?;
    }
  } catch (_) {
    // ignore malformed args
  }
  return null;
}

/// Applies a decoded AgentEvent's effect on the three browser-pane
/// providers above — shared by every SSE-consuming loop in this file (the
/// normal send path and the file-attach send path both parse agent_event
/// chunks independently; see chat_provider.dart's other `agent_event`
/// branches for why they're duplicated rather than shared).
void _applyBrowserPaneEvent(Ref ref, AgentEvent ev) {
  if (ev.toolName == 'browser_navigate' &&
      (ev.type == 'tool_executing' || ev.type == 'tool_result')) {
    ref.read(browserSessionActiveProvider.notifier).state = true;
    final url = _browserNavigateUrl(ev.args);
    if (url != null && url.isNotEmpty) {
      ref.read(browserCurrentUrlProvider.notifier).state = url;
    }
  } else if (ev.toolName == 'browser_close' && ev.type == 'tool_result') {
    ref.read(browserSessionActiveProvider.notifier).state = false;
    ref.read(browserCurrentUrlProvider.notifier).state = null;
    ref.read(browserFrameProvider.notifier).state = null;
  }
}

/// Web-search mode: when on, every message is enriched with live web results
/// (no keyword detection). Persisted server-side.
final webSearchModeProvider =
    StateNotifierProvider<WebSearchModeNotifier, bool>(
        (ref) => WebSearchModeNotifier(ref.read(apiClientProvider), ref));

class WebSearchModeNotifier extends StateNotifier<bool> {
  final MemoApiClient _api;
  final Ref _ref;
  WebSearchModeNotifier(this._api, this._ref) : super(true) {
    _init();
  }

  Future<void> _init() async {
    try {
      final enabled = await _api.getWebSearchEnabled();
      // Disposed while the GET was in flight — app_shell.dart invalidates
      // this provider on the auth-gate transition, and the replacement
      // notifier re-runs this. Same story as AgentEnabledNotifier._init.
      if (!mounted) return;
      state = enabled;
    } catch (e) {
      debugPrint('chat: web search init error: ${FriendlyError.describeGeneric(e)}');
      // leave default (on) on error
    }
  }

  Future<void> setEnabled(bool enabled) async {
    final previous = state;
    state = enabled;
    try {
      await _api.setWebSearchEnabled(enabled);
    } catch (e) {
      if (!mounted) return; // disposed mid-request — see _init
      state = previous;
      _ref.read(errorMessageProvider.notifier).state =
          L10n.t('web_search_toggle_error', {'e': FriendlyError.describeGeneric(e)});
    }
  }

  Future<void> toggle() => setEnabled(!state);
}

// ─── Messages ───────────────────────────────────────────────────

final messagesProvider =
    AsyncNotifierProvider<MessagesNotifier, List<ChatMessage>>(
      MessagesNotifier.new,
    );

class MessagesNotifier extends AsyncNotifier<List<ChatMessage>> {
  /// The status bar reads the model status every 30 seconds; a message that
  /// starts the local model must not leave it behind.
  void _noteStatus(String status) {
    final before = ref.read(streamingStatusProvider);
    ref.read(streamingStatusProvider.notifier).state = status;
    if (before.startsWith('model_starting:') !=
        status.startsWith('model_starting:')) {
      ref.invalidate(modelStatusProvider);
    }
  }

  CancelToken? _cancelToken;
  bool _stopped = false;

  /// Counts the sends of this notifier. A send that is no longer the current
  /// one ([detachStream], or a newer send) must not touch anything any more.
  int _run = 0;

  /// The current send is an Incognito one: its turn ends with the connection.
  bool _privateRun = false;

  /// The answer so far while "Streaming" is off and the screen does not show it.
  String _hiddenReply = '';

  /// The last answer ended with an error or could not be asked for. What waits
  /// behind it must not be sent on its own then.
  bool lastTurnFailed = false;

  /// A stop that the server has not confirmed yet. A new message waits for it,
  /// or the stop could hit the new turn.
  Future<void>? _stopping;

  Timer? _followTimer;
  int _followGen = 0;

  Timer? _delayedRefreshTimer;
  Timer? _settleTimer;
  int _settleGen = 0;

  /// What the answer looked like at the moment the user pressed stop (text,
  /// the model's current step, its reasoning, the tool calls so far). Taken in
  /// [stopStreaming] BEFORE the live overlay is cleared and put on screen by
  /// [_settleStoppedTurn], so the stopped answer stays where it was instead of
  /// disappearing until the server's saved copy arrives.
  ChatMessage? _stoppedSnapshot;

  // Riverpod can rebuild this exact same MessagesNotifier *instance* (not a
  // fresh one) when messagesProvider is invalidated while something is still
  // watching it (e.g. a chat switch, or — confirmed via a captured
  // [SEND-DEBUG] log from a real session — something during ordinary app
  // startup, before the user ever sends anything): build() -> onDispose ->
  // build() again on the same object. A plain `bool _disposed` flag, reset
  // once in build(), breaks in *both* directions across that reuse:
  //   - left unreset, it stays permanently `true` after the *first* such
  //     cycle for the rest of the session, so every future sendMessage()'s
  //     `finally` block permanently skips resetting isSendingProvider (BUG:
  //     the send/stop button gets stuck on "stop" forever, on every turn).
  //   - reset unconditionally in build(), it *un-disposes* an old, abandoned
  //     stream that is still running on this same reused object (started
  //     under the previous generation, e.g. from a chat just switched away
  //     from) — reintroducing BUG-H2, where that abandoned stream clobbers
  //     isSendingProvider for whatever new send is legitimately in progress.
  //
  // A generation counter fixes both: each build() bumps it, and each
  // sendMessage()/sendFile() call captures the generation that was current
  // when *it* started. A call only touches shared state (isSendingProvider,
  // `state`, etc.) while its captured generation still matches the live one
  // — once build() runs again, every older in-flight call's captured value
  // is stale and it correctly no-ops, while a *new* call started after that
  // rebuild captures the new generation and works normally.
  int _generation = 0;

  /// The chat this notifier's messages belong to — the client's own
  /// selection (activeChatIdProvider, set by switchTo), captured at build
  /// time and sent with every read/edit/delete. Reading "the backend's
  /// active chat" instead let another client's chat switch, landing between
  /// this client's switch and its read, show — or delete from — the wrong
  /// chat.
  String _chatId = '';
  int _userTurnEpoch = 0;

  void _timingStart() {
    final now = DateTime.now();
    ref.read(streamTimingProvider.notifier).state =
        StreamTiming(startedAt: now, lastActivity: now);
  }

  /// Records that the backend just said something. Throttled to once a
  /// second so a fast token stream doesn't rebuild the screen per token
  /// just for this.
  void _timingTouch({bool generatedToken = false}) {
    final t = ref.read(streamTimingProvider);
    if (t == null) return;
    final now = DateTime.now();
    final needFirstToken = generatedToken && t.firstTokenAt == null;
    if (!needFirstToken && now.difference(t.lastActivity) < const Duration(seconds: 1)) return;
    ref.read(streamTimingProvider.notifier).state = StreamTiming(
      startedAt: t.startedAt,
      lastActivity: now,
      firstTokenAt: t.firstTokenAt ?? (generatedToken ? now : null),
    );
  }

  void _timingEnd() => ref.read(streamTimingProvider.notifier).state = null;

  Future<List<ChatMessage>> _fetch(MemoApiClient api) async {
    try {
      return await api.getMessages(chatId: _chatId);
    } on DioException catch (e) {
      // Deleted on another device: an empty chat, not someone else's.
      if (e.response?.statusCode == 404) return const [];
      rethrow;
    }
  }

  @override
  Future<List<ChatMessage>> build() async {
    _generation++;
    lastTurnFailed = false; // that was another chat
    _stopped = false;
    _stoppedSnapshot = null;
    _settleGen++;
    ref.onDispose(() {
      _delayedRefreshTimer?.cancel();
      _settleTimer?.cancel();
      _followTimer?.cancel();
      _followGen++;
    });
    // BUG-ONB4: while the auth gate is up, the backend answers 401 — which
    // used to surface as a visible "Bir şeyler ters gitti" over the login
    // screen. The gate owns that state; mount as an empty chat instead.
    // (Notifier build may not `ref.watch` a stream provider — Riverpod
    // leaves the provider's future pending forever — and
    // `ref.listen`+`invalidateSelf` races the build's own completion, so
    // the "reload after login" half lives in chat_screen's widget listen,
    // alongside its existing errorMessageProvider listen.)
    final gate = ref.read(authGateProvider).valueOrNull;
    if (authGateBlocked(gate)) return const [];
    try {
      try {
        _chatId = await ref.read(activeChatIdProvider.future);
      } catch (_) {
        // Not knowing which chat is selected must not also fail loading
        // it: fall back to the backend's active chat, as before.
        _chatId = '';
      }
      final messages = await _fetch(ref.read(apiClientProvider));
      unawaited(_followRunningTurn(loaded: messages));
      return messages;
    } on DioException catch (e) {
      // A 401 despite a closed gate means the saved token went stale — the
      // gate's own probe is about to flip back to loginNeeded, which re-runs
      // this build via the watch above. No error UI of our own: the gate
      // overlay is the correct response, not an error message.
      if (e.response?.statusCode == 401) return const [];
      rethrow;
    }
  }

  /// The server's copy of the chat ([saved]) together with what exists only on
  /// this screen ([ChatMessage.localOnly]), each where it was.
  List<ChatMessage> _withLocal(List<ChatMessage> saved) {
    final shown = state.valueOrNull ?? const <ChatMessage>[];
    if (!shown.any((m) => m.localOnly)) return saved;
    final out = <ChatMessage>[];
    var next = 0;
    for (final m in shown) {
      if (m.localOnly) {
        out.add(m);
      } else if (next < saved.length) {
        out.add(saved[next++]);
      }
    }
    return out..addAll(saved.skip(next));
  }

  /// Where the message at [index] on this screen is in the server's copy, which
  /// has none of the local ones. Null for a message that is only here.
  int? _savedIndex(int index) {
    final shown = state.valueOrNull ?? const <ChatMessage>[];
    if (index < 0 || index >= shown.length || shown[index].localOnly) return null;
    return shown.take(index).where((m) => !m.localOnly).length;
  }

  /// After a failed send: whether the chat has the message all the same (the
  /// server saves it together with the error). When it has not, its bubble is
  /// taken away again; the composer gets the text back.
  Future<bool> _keptAfterFailure(
    ChatMessage sent,
    bool Function() abandoned, {
    required int savedBefore,
    required bool started,
  }) async {
    if (!_privateRun && await refresh(quiet: true)) {
      if (abandoned()) return true;
      final saved = (state.valueOrNull ?? const <ChatMessage>[]).where((m) => !m.localOnly);
      return saved
          .skip(savedBefore)
          .any((m) => m.isUser && m.content.trim() == sent.content.trim());
    }
    if (abandoned() || (!_privateRun && started)) return true;
    state = AsyncData([
      for (final m in state.valueOrNull ?? const <ChatMessage>[])
        if (!identical(m, sent)) m,
    ]);
    return false;
  }

  void addMessage(ChatMessage msg) {
    final current = [...(state.valueOrNull ?? <ChatMessage>[])];
    state = AsyncData([...current, msg]);
  }

  /// Shows that the open chat is still working on an answer we are not reading
  /// along with, and loads the answer when it is done. Every chat that is opened
  /// asks once. [assumeRunning]: we were reading along and the connection broke,
  /// so keep asking until the server can be reached again.
  Future<void> _followRunningTurn({
    bool assumeRunning = false,
    List<ChatMessage> loaded = const [],
  }) async {
    final chatId = _chatId;
    if (chatId.isEmpty) return;
    final token = ++_followGen;
    _followTimer?.cancel();
    final api = ref.read(apiClientProvider);
    bool stale() => token != _followGen;
    var seen = assumeRunning;
    while (true) {
      ChatTurnState? turn;
      try {
        turn = await api.getChatTurn(chatId);
        if (stale()) return;
      } catch (e) {
        if (stale()) return;
        // The server answered, but not this question: an older version.
        if (!seen || (e is DioException && e.response != null)) {
          _setWorking(false);
          return;
        }
      }
      if (ref.read(isSendingProvider)) {
        _setWorking(false);
        return;
      }
      if (turn != null) {
        if (!turn.running) break;
        seen = true;
        final question = turn.permission;
        if (question != null &&
            question.requestId != null &&
            !openPermissionRequests.contains(question.requestId)) {
          ref.read(agentEventBusProvider).emit(question);
        }
      }
      _setWorking(true);
      final pause = Completer<void>();
      _followTimer = Timer(const Duration(seconds: 2), pause.complete);
      await pause.future;
      if (stale()) return;
    }
    // Finished: either while we watched, or between loading the messages and
    // asking (then the question is the last thing we have).
    if (seen || (loaded.isNotEmpty && loaded.last.role == 'user')) {
      final result = await AsyncValue.guard(() => _fetch(api));
      if (stale()) return;
      if (result.hasValue && !ref.read(isSendingProvider)) {
        state = result.whenData(_withLocal);
      }
    }
    _setWorking(false);
    if (seen) ref.invalidate(chatListProvider);
  }

  void _setWorking(bool value) {
    if (value) lastTurnFailed = false;
    if (ref.read(chatWorkingProvider) != value) {
      ref.read(chatWorkingProvider.notifier).state = value;
    }
  }

  /// The connection broke while an answer was coming in. The answer goes on
  /// without us, so this is not "could not be sent". Returns false when it
  /// really was not. [before] is how many messages the chat had, [started]
  /// whether the server had begun to answer.
  Future<bool> _recoverLostConnection(
    bool Function() abandoned, {
    required int before,
    required bool started,
  }) async {
    if (_chatId.isEmpty || _privateRun) return false;
    final api = ref.read(apiClientProvider);
    try {
      final turn = await api.getChatTurn(_chatId);
      if (abandoned()) return true;
      if (!turn.running) {
        await refresh(quiet: true);
        if (abandoned()) return true;
        final now = state.valueOrNull ?? const <ChatMessage>[];
        final answered =
            now.length >= before + 2 && now.last.role == 'assistant';
        if (answered) {
          _clearLiveAnswer();
          ref.invalidate(chatListProvider);
        }
        return answered;
      }
    } catch (e) {
      if (abandoned()) return true;
      if (!started || (e is DioException && e.response != null)) return false;
      ref.read(errorMessageProvider.notifier).state =
          L10n.t('chat_connection_lost');
    }
    _clearLiveAnswer();
    ref.read(isSendingProvider.notifier).state = false;
    _timingEnd();
    _setWorking(true);
    unawaited(_followRunningTurn(assumeRunning: true));
    return true;
  }

  /// Takes the live answer off the screen.
  void _clearLiveAnswer() {
    ref.read(streamingContentProvider.notifier).state = '';
    ref.read(streamingModelRouteProvider.notifier).state = null;
    ref.read(streamingThinkingProvider.notifier).state = '';
    ref.read(streamingAgentEventsProvider.notifier).state = [];
    ref.read(streamingNarrationProvider.notifier).state = '';
    ref.read(streamingStatusProvider.notifier).state = '';
  }

  /// Stops reading along without stopping the answer: another chat is being
  /// opened. The server goes on writing it and saves it in its chat. The
  /// connection is closed at the next piece that arrives (a heartbeat comes every
  /// 10 seconds) and not at once: a message that is still on its way must not be
  /// torn off.
  void detachStream() {
    _run++;
    _followGen++;
    _followTimer?.cancel();
    if (_privateRun) _cancelToken?.cancel();
    _cancelToken = null;
    ref.read(isSendingProvider.notifier).state = false;
    _timingEnd();
    _clearLiveAnswer();
    _setWorking(false);
  }

  /// Ends a private answer that is being written; Incognito is switched off.
  void stopPrivateStream() {
    if (_privateRun && ref.read(isSendingProvider)) stopStreaming();
  }

  /// Tells the server to stop what is running in this chat. Closing the
  /// connection does not.
  Future<void> _stopOnServer(String chatId) async {
    final api = ref.read(apiClientProvider);
    final run = _run;
    for (var attempt = 0; attempt < 3; attempt++) {
      try {
        if (await api.stopChat(chatId).timeout(const Duration(seconds: 5))) return;
      } catch (e) {
        debugPrint('chat: stop failed: ${FriendlyError.describeGeneric(e)}');
        return;
      }
      // Nothing was running yet: the message may still be on its way.
      await Future<void>.delayed(const Duration(milliseconds: 400));
      if (_run != run) return;
    }
  }

  /// The stop button: ends the answer on the server, whatever kind of turn it is,
  /// and keeps on screen what was there. See [detachStream] for leaving a chat.
  void stopStreaming() {
    final chatId = _chatId.isNotEmpty
        ? _chatId
        : (ref.read(activeChatIdProvider).valueOrNull ?? '');
    // [_privateRun] is about the last send, which may be long over and was
    // perhaps made in another chat.
    final private = _privateRun && ref.read(isSendingProvider);
    if (!private && chatId.isNotEmpty && ref.read(chatBusyProvider)) {
      final stopping = _stopOnServer(chatId);
      _stopping = stopping;
      unawaited(stopping.whenComplete(() {
        if (identical(_stopping, stopping)) _stopping = null;
      }));
    }
    if (!ref.read(isSendingProvider)) {
      // We are not reading along: load what the server saved.
      final following = _followGen;
      _stopping?.whenComplete(() {
        if (following == _followGen) {
          unawaited(_followRunningTurn(assumeRunning: true));
        }
      });
      return;
    }

    _stopped = true;
    final shownText = ref.read(streamingContentProvider);
    final shownStep = ref.read(streamingNarrationProvider);
    final shownThinking = ref.read(streamingThinkingProvider);
    final shownEvents = ref.read(streamingAgentEventsProvider);
    final shownBody = shownText.isNotEmpty
        ? shownText
        : (shownStep.isNotEmpty ? shownStep : _hiddenReply);
    if (shownBody.isNotEmpty || shownThinking.isNotEmpty || shownEvents.isNotEmpty) {
      final route = ref.read(streamingModelRouteProvider);
      final marker = L10n.t('stream_stopped_marker');
      _stoppedSnapshot = ChatMessage(
        role: 'assistant',
        content: shownBody.isEmpty ? marker : '$shownBody\n\n$marker',
        thinking: shownThinking.isEmpty ? null : shownThinking,
        agentEvents: shownEvents.isEmpty ? null : List<AgentEvent>.of(shownEvents),
        routeProvider: route?.provider ?? '',
        routeModel: route?.model ?? '',
        localOnly: _privateRun,
        timestamp: DateTime.now().toIso8601String().substring(11, 19),
      );
    }
    _cancelToken?.cancel();
    _cancelToken = null;
    ref.read(isSendingProvider.notifier).state = false;
    _timingEnd();
    _clearLiveAnswer();
  }

  /// Ends a turn the user stopped. The stopped answer is put back on screen
  /// from [_stoppedSnapshot] right away, then replaced by the server's saved
  /// copy as soon as that exists: the server records a stopped turn a moment
  /// after the connection closes, so a reload straight after the stop can
  /// still find the conversation without it. A failed reload counts as "not
  /// recorded yet"; if the server still has nothing after the last try the
  /// answer STAYS on screen and the person is told it is not saved.
  Future<void> _settleStoppedTurn({ChatMessage? kept, int attempt = 0, int token = 0}) async {
    final myGeneration = _generation;
    if (attempt == 0) {
      token = ++_settleGen;
      kept = _stoppedSnapshot;
      _stoppedSnapshot = null;
      if (kept != null) {
        state = AsyncData([...(state.valueOrNull ?? <ChatMessage>[]), kept]);
      }
      if (_privateRun) return; // the server keeps nothing of it
    }
    // A new send or a chat switch has taken over the screen: this chain must
    // not write over it.
    bool stale() => _generation != myGeneration || token != _settleGen;
    final result = await AsyncValue.guard(
      () => _fetch(ref.read(apiClientProvider)),
    );
    if (stale()) return;
    if (kept == null) {
      if (result.hasValue) state = result.whenData(_withLocal);
      // Stopped before anything was shown: the server's note about it can come
      // a moment later.
      if (attempt < 5 && result.valueOrNull?.lastOrNull?.role == 'user') {
        _settleTimer?.cancel();
        _settleTimer = Timer(const Duration(milliseconds: 1200), () {
          if (!stale()) _settleStoppedTurn(attempt: attempt + 1, token: token);
        });
      }
      return;
    }
    final saved = result.valueOrNull;
    if (saved != null && saved.isNotEmpty && saved.last.role == 'assistant') {
      state = result.whenData(_withLocal);
      return;
    }
    if (saved != null) state = AsyncData([..._withLocal(saved), kept]);
    if (attempt >= 5) {
      ref.read(errorMessageProvider.notifier).state = L10n.t('stopped_answer_unsaved');
      return;
    }
    _settleTimer?.cancel();
    final keptNow = kept;
    _settleTimer = Timer(const Duration(milliseconds: 1200), () {
      if (!stale()) {
        _settleStoppedTurn(kept: keptNow, attempt: attempt + 1, token: token);
      }
    });
  }

  /// Loads the chat again and reports whether that worked. When it does not, the
  /// conversation that is on the screen stays there: the server being away for a
  /// moment used to replace it with an error page.
  Future<bool> refresh({bool quiet = false}) async {
    final myGeneration = _generation;
    final result = await AsyncValue.guard(
      () => _fetch(ref.read(apiClientProvider)),
    );
    // The await above can outlive this generation (chat switched away from —
    // see the BUG-H2 guards in sendMessage/sendFile, which are refresh()'s
    // main callers). Writing `state` after a rebuild would touch state that
    // no longer belongs to this call.
    if (_generation != myGeneration) return false;
    if (result.hasError && state.hasValue) {
      if (!quiet) {
        ref.read(errorMessageProvider.notifier).state =
            FriendlyError.describeGeneric(result.error!);
      }
      return false;
    }
    state = result.whenData(_withLocal);
    return result.hasValue;
  }

  /// Poll background main-agent turns without replacing an in-flight user stream.
  Future<void> refreshIfIdle(String chatId) async {
    if (_chatId != chatId || ref.read(isSendingProvider)) return;
    final generation = _generation;
    final epoch = _userTurnEpoch;
    final result = await AsyncValue.guard(() => _fetch(ref.read(apiClientProvider)));
    if (_generation != generation || epoch != _userTurnEpoch || _chatId != chatId ||
        ref.read(isSendingProvider)) {
      return;
    }
    // A transient polling failure must not hide an already loaded conversation.
    if (result.hasValue) {
      final merged = _withLocal(result.requireValue);
      // A stopped turn can be visible locally before the backend saves it.
      if (_stopped && merged.length < (state.valueOrNull?.length ?? 0)) {
        return;
      }
      state = AsyncData(merged);
    }
  }

  Future<void> updateMessage(int index, String newContent) async {
    final api = ref.read(apiClientProvider);
    try {
      final saved = _savedIndex(index);
      if (saved != null) {
        await api.updateMessage(saved, newContent, chatId: _chatId);
      }
      final current = [...(state.valueOrNull ?? <ChatMessage>[])];
      if (index >= 0 && index < current.length) {
        current[index] = current[index].withContent(newContent);
        state = AsyncData(current);
      }
    } catch (e) {
      ref.read(errorMessageProvider.notifier).state =
          '${L10n.t('error')}: ${L10n.t('message_update_failed')} (${FriendlyError.describeGeneric(e)})';
    }
  }

  Future<void> deleteMessage(int index) async {
    final api = ref.read(apiClientProvider);
    try {
      final saved = _savedIndex(index);
      if (saved != null) await api.deleteMessage(saved, chatId: _chatId);
      final current = [...(state.valueOrNull ?? <ChatMessage>[])];
      if (index >= 0 && index < current.length) {
        current.removeAt(index);
        state = AsyncData(current);
      }
    } catch (e) {
      ref.read(errorMessageProvider.notifier).state =
          '${L10n.t('error')}: ${L10n.t('message_delete_failed')} (${FriendlyError.describeGeneric(e)})';
    }
  }

  /// Where the message at [index] on this screen is in the server's chat, or null
  /// when the server does not have it (Incognito, /remember).
  int? savedIndexOf(int index) => _savedIndex(index);

  bool _askingAgain = false;

  /// Asks a question again: the one at [index], or the one that the answer at
  /// [index] belongs to, with [newText] in place of its text when it was edited.
  /// The question and everything after it are removed first; its picture or
  /// document goes out with it once more. What could not be sent goes back into
  /// the composer.
  Future<void> askAgain(int index, {String? newText}) async {
    if (_askingAgain || ref.read(chatBusyProvider) || ref.read(incognitoProvider)) return;
    final shown = state.valueOrNull ?? const <ChatMessage>[];
    if (index < 0 || index >= shown.length || _chatId.isEmpty) return;
    var asked = index;
    while (asked >= 0 && (!shown[asked].isUser || shown[asked].localOnly)) {
      asked--;
    }
    if (asked < 0) return;
    final question = shown[asked];
    final text = (newText ?? question.content).trim();
    final saved = _savedIndex(asked);
    if (saved == null || (text.isEmpty && !question.hasImage && !question.hasFile)) return;

    _askingAgain = true;
    final api = ref.read(apiClientProvider);
    final chatId = _chatId;
    final myGeneration = _generation;
    try {
      final stopping = _stopping;
      if (stopping != null) await stopping;
      // Positions may have moved: another device can write in this chat too.
      final server = await api.getMessages(chatId: chatId);
      if (_generation != myGeneration || ref.read(chatBusyProvider)) return;
      if (saved >= server.length ||
          !server[saved].isUser ||
          server[saved].content.trim() != question.content.trim()) {
        state = AsyncData(_withLocal(server));
        ref.read(errorMessageProvider.notifier).state = L10n.t('ask_again_changed');
        return;
      }
      final attachment = await api.truncateMessages(saved, chatId: chatId);
      final draft = ComposerDraft(
        text: text,
        fileBytes: attachment?.bytes,
        fileName: attachment?.name,
      );
      if (_generation != myGeneration || ref.read(isSendingProvider)) {
        // Another chat was opened meanwhile: the question waits in its own.
        ref.read(composerReturnProvider.notifier).state = (chatId, draft);
        return;
      }
      state = AsyncData(
          [...(state.valueOrNull ?? const <ChatMessage>[]).take(asked)]);
      final sent = attachment == null
          ? await sendMessage(text)
          : await sendFile(text, fileBytes: attachment.bytes, fileName: attachment.name);
      if (!sent) ref.read(composerReturnProvider.notifier).state = (chatId, draft);
    } catch (e) {
      ref.read(errorMessageProvider.notifier).state =
          L10n.t('ask_again_failed', {'e': FriendlyError.describeGeneric(e)});
      if (_generation == myGeneration && !ref.read(isSendingProvider)) {
        await refresh(quiet: true); // what the server has now is what counts
      }
    } finally {
      _askingAgain = false;
    }
  }

  /// Saves [content] and returns what to say about it.
  Future<String> _remember(String content, MemoApiClient api) async {
    // Nothing said in Incognito is kept, and the chat that is open behind it is
    // not where it was said.
    if (ref.read(incognitoProvider)) return L10n.t('memory_remember_incognito');
    final saved = await api.rememberInChat(content, _chatId);
    if (!saved.saved) {
      return L10n.t(
        saved.reason == 'memory_off'
            ? 'memory_remember_off'
            : 'memory_remember_no_project',
      );
    }
    return saved.project.isEmpty
        ? L10n.t('memory_remembered', {'text': content})
        : L10n.t('memory_remembered_project', {
            'text': content,
            'project': saved.project,
          });
  }

  /// Runs a memory command (/remember, /forget, /insight), which never goes to
  /// the model. Returns whether it worked, or null when [message] is none. The
  /// bubbles it shows exist only here: the server's chat does not have them.
  Future<bool?> _handleMemoryCommand(String message, MemoApiClient api) async {
    final trimmed = message.trim();
    if (trimmed.startsWith('/remember ')) {
      final content = trimmed.substring('/remember '.length).trim();
      if (content.isEmpty) return null;
      try {
        final answer = await _remember(content, api);
        final ts = DateTime.now().toIso8601String().substring(11, 19);
        final current = state.valueOrNull ?? [];
        state = AsyncData([
          ...current,
          ChatMessage(role: 'user', content: trimmed, timestamp: ts, localOnly: true),
          ChatMessage(
            role: 'assistant',
            content: answer,
            timestamp: ts,
            localOnly: true,
          ),
        ]);
      } catch (e) {
        ref.read(errorMessageProvider.notifier).state =
            L10n.t('memory_cmd_save_failed', {'e': FriendlyError.describeGeneric(e)});
        return false;
      }
      return true;
    }
    if (trimmed == '/insight') {
      final ts = DateTime.now().toIso8601String().substring(11, 19);
      final current = state.valueOrNull ?? [];
      state = AsyncData([
        ...current,
        ChatMessage(role: 'user', content: trimmed, timestamp: ts, localOnly: true),
      ]);
      try {
        final lang = L10n.locale == MemoLocale.en ? 'en' : 'tr';
        final insight = await api.generateSelfInsight(lang: lang);
        state = AsyncData([
          ...state.valueOrNull ?? current,
          ChatMessage(role: 'assistant', content: insight, timestamp: ts, localOnly: true),
        ]);
      } catch (e) {
        ref.read(errorMessageProvider.notifier).state =
            L10n.t('insight_failed', {'e': FriendlyError.describeGeneric(e)});
      }
      return true;
    }
    if (trimmed.startsWith('/forget ')) {
      final pattern = trimmed.substring('/forget '.length).trim();
      if (pattern.isEmpty) return null;
      // Nothing is deleted here: the app shell opens ForgetDialog, which
      // shows what matches and lets the person choose.
      ref.read(forgetRequestProvider.notifier).state = pattern;
      return true;
    }
    return null;
  }

  /// Sends [message] to the open chat. False when it did not get there: the text
  /// belongs back into the composer then.
  Future<bool> sendMessage(String message) async {
    if (ref.read(isSendingProvider)) return false;
    final myGeneration = _generation;
    final myRun = ++_run;
    // A chat switch, a rebuild or a newer send has taken over: this call must not
    // touch anything any more.
    bool abandoned() => _generation != myGeneration || _run != myRun;
    // Claim the sending state synchronously, right after the guard check,
    // with no `await` in between — otherwise two sendMessage() calls fired
    // back-to-back (double Enter press, OS key-repeat while Enter is held,
    // a double click on the send button) can both read isSendingProvider as
    // false and both proceed, since the claim used to happen after
    // `await _handleMemoryCommand` below. That let two overlapping requests
    // race through, clobbering the shared _cancelToken field and appending
    // two user-message bubbles for what was a single send.
    _userTurnEpoch++;
    ref.read(isSendingProvider.notifier).state = true;
    // Whatever the quota card was saying is about the previous turn: the
    // conversation has moved on (an automatic "continue" lands here too).
    ref.read(quotaNoticeProvider.notifier).dismissActive();
    _timingStart();
    ref.read(streamingModelRouteProvider.notifier).state = null;

    _stopped = false;
    _stoppedSnapshot = null;
    _settleGen++; // a stopped turn still settling must not write over this send
    _settleTimer?.cancel();
    final cancelToken = CancelToken();
    _cancelToken = cancelToken;
    _privateRun = ref.read(incognitoProvider);
    _hiddenReply = '';
    lastTurnFailed = false;
    _followGen++; // nothing to follow: we read along ourselves
    _followTimer?.cancel();
    _setWorking(false);
    final api = ref.read(apiClientProvider);

    // Intercept /remember and /forget before sending to AI
    final command = await _handleMemoryCommand(message, api);
    if (command != null) {
      if (abandoned()) return true;
      ref.read(isSendingProvider.notifier).state = false;
      _timingEnd();
      return command;
    }

    // Reset the token counter for this new turn.
    ref.read(tokenUsageProvider.notifier).state = null;

    // Optimistically add user message only (assistant handled via streamingContent)
    final timestamp = DateTime.now().toIso8601String().substring(11, 19);
    final userMsg = ChatMessage(
      role: 'user',
      content: message,
      timestamp: timestamp,
      localOnly: _privateRun,
    );

    final current = state.valueOrNull ?? [];
    final savedBefore = current.where((m) => !m.localOnly).length;
    state = AsyncData([...current, userMsg]);
    var started = false; // the server has begun to answer
    var ended = false; // and has said that it is done

    try {
      // Read before the wait: the message belongs to the chat it was typed in.
      final activeChatId = ref.read(activeChatIdProvider).valueOrNull;
      final stopping = _stopping;
      if (stopping != null) await stopping;
      final streamingEnabled = ref.read(streamingEnabledProvider);
      String fullReply = '';
      ModelRoute? modelRoute;
      String fullThinking = '';
      List<AgentEvent> finalAgentEvents = [];
      int memoryUsed = 0;
      MessageStats? finalStats;
      // Absolute path of an image this turn generated, carried on a
      // 'generated_image' marker chunk. Null on every ordinary text turn.
      String? generatedImagePath;

      // A private message never goes to a CLI chat: that would save it there.
      final cliProvider = activeChatId != null && !_privateRun
          ? await api.getChatCLIProvider(activeChatId)
          : '';

      if (cliProvider.isNotEmpty && activeChatId != null) {
        // CLI-backed chat: no fixed timeout (the job can run far longer than
        // a normal reply and is tracked server-side independent of this
        // connection), and no agent_event/usage/activity chunks — the CLI
        // does its own tool work opaquely, Memo never sees it.
        final stream = api.sendCLIMessageStream(
          activeChatId,
          message,
          cancelToken: cancelToken,
        );
        await for (final chunk in stream) {
          if (abandoned()) break;
          started = true;
          if (chunk.done) ended = true;
          _timingTouch();
          if (chunk.stats != null) {
            finalStats = chunk.stats;
          }
          if (chunk.finishReason == 'heartbeat') continue;
          fullReply += chunk.content;
            if (chunk.content.isNotEmpty) {
              // The final answer has arrived; it replaces the live text of
              // the last step, which was showing the same words.
              ref.read(streamingNarrationProvider.notifier).state = '';
            }
          if (streamingEnabled) {
            ref.read(streamingContentProvider.notifier).state = fullReply;
          } else {
            _hiddenReply = fullReply;
          }
        }
        if (abandoned()) return true;
        if (_stopped) {
          _stopped = false;
          // Clear the overlay synchronously (before any await) — touching
          // ref after `await refresh()` can hit a disposed/rebuilt notifier
          // instance. The backend now persists the partial reply (Faz G), so
          // refresh() repaints it from the message list.
          ref.read(streamingContentProvider.notifier).state = '';
          ref.read(streamingModelRouteProvider.notifier).state = null;
          await _settleStoppedTurn();
          return true;
        }
      } else {
        // "Streaming" off only changes what is shown: the text appears when it is
        // complete. The request is the same, or an agent's permission questions
        // would reach nobody and long answers would run into a timeout.
        final stream = api.sendMessageStream(
          message,
          chatId: activeChatId,
          cancelToken: cancelToken,
        );

        // Backend budgets up to 5 minutes for a single generation (local model
        // prefill on slow/CPU hardware, or a long agent tool run), and sends no
        // heartbeat while waiting for the first chunk. A shorter client-side
        // timeout here would abort — and lose — a response the backend was
        // still legitimately producing, so both modes must match that budget.
        final isAgentMode = ref.read(agentEnabledProvider);
        const streamTimeout = Duration(seconds: 300);

        var lastStreamUiFlush = DateTime.fromMillisecondsSinceEpoch(0);
        var contentDirty = false;
        var thinkingDirty = false;
        await for (final chunk in stream.timeout(
          streamTimeout,
          onTimeout: (sink) => sink.addError(
            Exception(isAgentMode
                ? L10n.t('error_agent_timeout')
                : L10n.t('error_server_timeout')),
          ),
        )) {
          if (abandoned()) break;
          started = true;
          if (chunk.done) ended = true;
          // Any chunk — the backend's periodic heartbeat included — proves
          // the turn is alive; a heartbeat carries nothing else.
          final hasGenToken =
              chunk.finishReason != 'heartbeat' &&
              chunk.finishReason != 'status' &&
              chunk.finishReason != 'usage' &&
              chunk.finishReason != 'model_route' &&
              chunk.finishReason != 'agent_event' &&
              chunk.finishReason != 'browser_frame' &&
              chunk.finishReason != 'memory_used' &&
              chunk.finishReason != 'generated_image' &&
              chunk.finishReason != 'activity' &&
              (chunk.content.isNotEmpty || (chunk.thinking?.isNotEmpty ?? false));
          _timingTouch(generatedToken: hasGenToken);
          if (chunk.stats != null) {
            finalStats = chunk.stats;
          }
          if (chunk.finishReason == 'heartbeat') continue;
          // The allowance ran out / is running low: a metadata marker, never
          // reply text (see internal/models/quota_signal.go).
          if (chunk.finishReason == 'quota_exhausted' || chunk.finishReason == 'quota_low') {
            ref.read(quotaNoticeProvider.notifier).showFromMarker(
                  ref.read(activeChatIdProvider).valueOrNull ?? '',
                  chunk.content,
                );
            continue;
          }
          if (chunk.finishReason == 'model_route') {
            try {
              final data = json.decode(chunk.content);
              if (data is Map<String, dynamic>) {
                final parsed = ModelRoute.fromJson(data);
                if (parsed.model.isNotEmpty) {
                  modelRoute = parsed;
                  ref.read(streamingModelRouteProvider.notifier).state = parsed;
                }
              }
            } catch (_) {}
          } else if (chunk.finishReason == 'status') {
            // Pre-token status (e.g. web_search) — show in the typing line.
            _noteStatus(chunk.content);
          } else if (chunk.finishReason == 'activity') {
            // Orchestra plan/specialist progress — no UI consumes this
            // anymore (the old right-side activity panel was removed), so
            // just drop it.
          } else if (chunk.finishReason == 'usage') {
            try {
              final decoded = json.decode(chunk.content);
              if (decoded is Map<String, dynamic>) {
                ref.read(tokenUsageProvider.notifier).state =
                    TokenUsage.fromJson(decoded);
              }
            } catch (e) {
              debugPrint('chat_provider: malformed usage SSE chunk: $e');
            }
          } else if (chunk.finishReason == 'agent_event') {
            try {
              final ev = AgentEvent.fromJson(json.decode(chunk.content));
              if (ev.type == 'narration_delta') {
                // The model's current step, as it is being written.
                if (streamingEnabled) {
                  ref.read(streamingNarrationProvider.notifier).state +=
                      ev.content ?? '';
                }
              } else {
                if (ev.type == 'narration') {
                  // The step is over and tools follow: its text now lives in
                  // the timeline, in order with them.
                  ref.read(streamingNarrationProvider.notifier).state = '';
                }
                if (ev.type == 'permission_request') {
                  ref.read(agentEventBusProvider).emit(ev);
                }
                final currentEvents = foldAgentEvent(
                    ref.read(streamingAgentEventsProvider), ev);
                _applyBrowserPaneEvent(ref, ev);
                ref.read(streamingAgentEventsProvider.notifier).state =
                    currentEvents;
                finalAgentEvents = currentEvents;
              }
            } catch (e) {
              debugPrint('chat_provider: malformed agent_event SSE chunk: $e');
            }
          } else if (chunk.finishReason == 'browser_frame') {
            try {
              ref.read(browserFrameProvider.notifier).state =
                  BrowserFrame.fromJson(json.decode(chunk.content));
            } catch (e) {
              // ignore parse errors — same defensive convention as agent_event above
            }
          } else if (chunk.finishReason == 'memory_used') {
            memoryUsed = int.tryParse(chunk.content) ?? 0;
          } else if (chunk.finishReason == 'generated_image') {
            // Image-generation turn (image-output-only model): the content
            // is the saved file's absolute path, not reply text. The
            // backend persists it as the message's image_path too, so a
            // later reload shows the same bubble — this is just what makes
            // it appear without waiting for one.
            generatedImagePath = chunk.content;
          } else {
            // First real content — clear any pre-token status (e.g. web_search).
            if (ref.read(streamingStatusProvider).isNotEmpty) _noteStatus('');
            if (chunk.content.isNotEmpty) {
              fullReply += chunk.content;
              if (!streamingEnabled) _hiddenReply = fullReply;
              contentDirty = true;
              // The final answer has arrived; it replaces the live text of
              // the last step, which was showing the same words.
              if (ref.read(streamingNarrationProvider).isNotEmpty) {
                ref.read(streamingNarrationProvider.notifier).state = '';
              }
            }
            if ((chunk.thinking ?? '').isNotEmpty) {
              fullThinking += chunk.thinking!;
              thinkingDirty = true;
            }

            // Coalesce streaming provider updates (~20fps) so fast token bursts
            // don't re-parse Markdown and re-layout the chat list on every token.
            if (streamingEnabled && (contentDirty || thinkingDirty)) {
              final now = DateTime.now();
              if (now.difference(lastStreamUiFlush).inMilliseconds >= 50) {
                lastStreamUiFlush = now;
                if (contentDirty) {
                  ref.read(streamingContentProvider.notifier).state = fullReply;
                  contentDirty = false;
                }
                if (thinkingDirty) {
                  ref.read(streamingThinkingProvider.notifier).state = fullThinking;
                  thinkingDirty = false;
                }
              }
            }
          }
        }
        if (!abandoned() && streamingEnabled && !_stopped) {
          if (contentDirty) {
            ref.read(streamingContentProvider.notifier).state = fullReply;
          }
          if (thinkingDirty) {
            ref.read(streamingThinkingProvider.notifier).state = fullThinking;
          }
        }

        // A chat switch mid-stream (ActiveChatIdNotifier.switchTo) calls
        // detachStream() then ref.invalidate(messagesProvider); Riverpod
        // doesn't cancel this coroutine, so execution reaches here
        // regardless. Touching a shared provider like isSendingProvider
        // below would clobber whatever the newly-active chat's own send is
        // doing (BUG-H2). Bail before touching anything once that's happened.
        if (abandoned()) return true;

        if (_stopped) {
          _stopped = false;
          // Clear synchronously before awaiting — see the matching comment in
          // the CLI branch above. Backend persists the partial (Faz G).
          _clearLiveAnswer();
          await _settleStoppedTurn();
          return true;
        }
      }

      // The stream broke off without its last chunk: the connection is gone, the
      // turn is not.
      if (!ended &&
          await _recoverLostConnection(abandoned,
              before: current.length, started: started)) {
        return true;
      }
      if (abandoned()) return true;
      if (!ended && !started) {
        lastTurnFailed = true;
        return await _keptAfterFailure(userMsg, abandoned,
            savedBefore: savedBefore, started: false);
      }

      // Append final assistant message to the list
      final list = [...(state.valueOrNull ?? <ChatMessage>[])];
      // generatedImagePath is checked alongside the text/thinking/event
      // conditions because an image turn legitimately has an empty body —
      // the image is the whole message — and without it the bubble was
      // dropped here and only reappeared after a full reload.
      if (fullReply.isNotEmpty ||
          fullThinking.isNotEmpty ||
          finalAgentEvents.isNotEmpty ||
          generatedImagePath != null) {
        list.add(
          ChatMessage(
            role: 'assistant',
            content: fullReply,
            thinking: fullThinking.isNotEmpty ? fullThinking : null,
            routeProvider: modelRoute?.provider ?? '',
            routeModel: modelRoute?.model ?? '',
            imagePath: generatedImagePath,
            timestamp: timestamp,
            localOnly: _privateRun,
            agentEvents: finalAgentEvents.isNotEmpty ? finalAgentEvents : null,
            memoryUsed: memoryUsed,
            tokens: finalStats?.completionTokens ?? 0,
            durationSecs: finalStats?.totalDuration ?? 0.0,
            tokensPerSecond: finalStats?.tokensPerSecond ?? 0.0,
          ),
        );
      }
      state = AsyncData(list);

      // Clear streaming state before refresh to avoid stale UI
      ref.read(streamingContentProvider.notifier).state = '';
      ref.read(streamingModelRouteProvider.notifier).state = null;
      ref.read(streamingThinkingProvider.notifier).state = '';
      ref.read(streamingAgentEventsProvider.notifier).state = [];
          ref.read(streamingNarrationProvider.notifier).state = '';
      ref.read(streamingStatusProvider.notifier).state = '';

      // Refresh chat metadata — wait a beat so async title generation finishes
      ref.invalidate(chatListProvider);
      _delayedRefreshTimer?.cancel();
      _delayedRefreshTimer = Timer(const Duration(seconds: 2), () {
        if (_generation == myGeneration) ref.invalidate(chatListProvider);
      });
      return true;
    } catch (e) {
      if (abandoned()) return true;
      _stopped = false;
      if (e is! TurnFailedException &&
          await _recoverLostConnection(abandoned,
              before: current.length, started: started)) {
        return true;
      }
      lastTurnFailed = true;
      // Stopped on another device: the chat says so itself.
      if (e is! TurnFailedException || !e.wasStopped) {
        ref.read(errorMessageProvider.notifier).state =
            '${L10n.t('error')}: ${L10n.t('message_send_failed')} (${FriendlyError.describeGeneric(e)})';
      }
      _refreshOnEntitlementError(e);
      ref.read(streamingContentProvider.notifier).state = '';
      ref.read(streamingModelRouteProvider.notifier).state = null;
      ref.read(streamingThinkingProvider.notifier).state = '';
      ref.read(streamingAgentEventsProvider.notifier).state = [];
          ref.read(streamingNarrationProvider.notifier).state = '';
      ref.read(streamingStatusProvider.notifier).state = '';
      // The stream's own error chunk (thrown as an Exception by
      // sendMessageStream, see its "must NOT be swallowed" comment) is the
      // backend's own terminal message for this turn — permission-timeout
      // cancellation and an Orchestra chief failure both end a turn this
      // way. The backend already persisted it (e.g. "Agent execution
      // cancelled (permission timeout)"), but this catch block only ever
      // showed a generic toast and left `state` untouched: the real message
      // was invisible until the next full reload pulled it in. refresh()
      // pulls it in immediately, matching every other terminal path above
      // (_stopped, the CLI branch) which already call it.
      return await _keptAfterFailure(userMsg, abandoned,
          savedBefore: savedBefore, started: started);
    } finally {
      if (identical(_cancelToken, cancelToken)) _cancelToken = null;
      if (!abandoned()) {
        ref.read(isSendingProvider.notifier).state = false;
        _timingEnd();
      }
    }
  }

  void _refreshOnEntitlementError(Object e) {
    final lower = e.toString().toLowerCase();
    if (lower.contains('403') ||
        lower.contains('402') ||
        lower.contains('not allowed') ||
        lower.contains('usage allowance has ended') ||
        lower.contains('kullanım hakkı sona')) {
      ref.invalidate(providerListProvider);
      ref.invalidate(activeProviderTypeProvider);
      ref.invalidate(subscriptionsProvider);
      ref.invalidate(gatewayModelsProvider);
    }
  }

  /// [filePath] is desktop's real filesystem path; [fileBytes]+[fileName]
  /// is web's representation (no filesystem to point a path at) — see
  /// chat_input.dart's picker handlers, which populate whichever of the
  /// two the platform actually gave back. Exactly one of filePath/
  /// fileBytes is expected to be non-null; fileName is required either
  /// way since desktop's own basename is derived from filePath but web
  /// has nothing else to derive it from.
  ///
  /// False when the file did not get to the chat, as in [sendMessage].
  Future<bool> sendFile(
    String message, {
    String? filePath,
    Uint8List? fileBytes,
    String? fileName,
  }) async {
    if (ref.read(isSendingProvider)) return false;
    final myGeneration = _generation;
    final myRun = ++_run;
    bool abandoned() => _generation != myGeneration || _run != myRun; // see sendMessage

    _stopped = false;
    _stoppedSnapshot = null;
    _settleGen++; // a stopped turn still settling must not write over this send
    _settleTimer?.cancel();
    final cancelToken = CancelToken();
    _cancelToken = cancelToken;
    _privateRun = ref.read(incognitoProvider);
    _hiddenReply = '';
    lastTurnFailed = false;
    _followGen++; // nothing to follow: we read along ourselves
    _followTimer?.cancel();
    _setWorking(false);
    final api = ref.read(apiClientProvider);

    _userTurnEpoch++;
    ref.read(isSendingProvider.notifier).state = true;
    // Whatever the quota card was saying is about the previous turn: the
    // conversation has moved on (an automatic "continue" lands here too).
    ref.read(quotaNoticeProvider.notifier).dismissActive();
    _timingStart();
    ref.read(streamingModelRouteProvider.notifier).state = null;

    final resolvedFileName =
        fileName ?? (filePath != null ? p.basename(filePath) : 'file');
    final ext = resolvedFileName.split('.').last.toLowerCase();
    final isImage = ['png', 'jpg', 'jpeg', 'gif', 'webp', 'bmp'].contains(ext);

    final userMsg = ChatMessage(
      role: 'user',
      content: message,
      imagePath: isImage ? filePath : null,
      // A picture without a path (web) has nothing to show yet but its name.
      fileName: isImage && filePath != null ? '' : resolvedFileName,
      localOnly: _privateRun,
      timestamp: DateTime.now().toIso8601String().substring(11, 19),
    );

    final current = state.valueOrNull ?? [];
    final savedBefore = current.where((m) => !m.localOnly).length;
    state = AsyncData([...current, userMsg]);
    var started = false;
    var ended = false;

    try {
      // Read before the wait: the file belongs to the chat it was attached in.
      final activeChatId = ref.read(activeChatIdProvider).valueOrNull;
      final stopping = _stopping;
      if (stopping != null) await stopping;
      final streamingEnabled = ref.read(streamingEnabledProvider);
      String fullReply = '';
      ModelRoute? modelRoute;
      String fullThinking = '';
      List<AgentEvent> finalAgentEvents = [];
      int memoryUsed = 0;
      MessageStats? finalStats;
      String? generatedImagePath; // see sendMessage

      final stream = api.sendFileStream(
        message,
        filePath: filePath,
        fileBytes: fileBytes,
        fileName: resolvedFileName,
        chatId: activeChatId,
        cancelToken: cancelToken,
      );

      final isAgentMode = ref.read(agentEnabledProvider);

      await for (final chunk in stream.timeout(
        const Duration(seconds: 300),
        onTimeout: (sink) => sink.addError(
          Exception(isAgentMode
              ? L10n.t('error_agent_timeout')
              : L10n.t('error_server_timeout')),
        ),
      )) {
        if (abandoned()) break;
        started = true;
        if (chunk.done) ended = true;
        _timingTouch();
        if (chunk.stats != null) {
          finalStats = chunk.stats;
        }
        if (chunk.finishReason == 'heartbeat') continue;
        // The allowance ran out / is running low: a metadata marker, never
        // reply text (see internal/models/quota_signal.go).
        if (chunk.finishReason == 'quota_exhausted' || chunk.finishReason == 'quota_low') {
          ref.read(quotaNoticeProvider.notifier).showFromMarker(
                ref.read(activeChatIdProvider).valueOrNull ?? '',
                chunk.content,
              );
          continue;
        }
        if (chunk.finishReason == 'model_route') {
          try {
            final data = json.decode(chunk.content);
            if (data is Map<String, dynamic>) {
              final parsed = ModelRoute.fromJson(data);
              if (parsed.model.isNotEmpty) {
                modelRoute = parsed;
                ref.read(streamingModelRouteProvider.notifier).state = parsed;
              }
            }
          } catch (_) {}
        } else if (chunk.finishReason == 'status') {
          _noteStatus(chunk.content);
        } else if (chunk.finishReason == 'activity' || chunk.finishReason == 'usage') {
          try {
            final decoded = json.decode(chunk.content);
            if (decoded is Map<String, dynamic> && chunk.finishReason == 'usage') {
              ref.read(tokenUsageProvider.notifier).state =
                  TokenUsage.fromJson(decoded);
            }
          } catch (e) {
            debugPrint('chat_provider: malformed activity/usage SSE chunk: $e');
          }
        } else if (chunk.finishReason == 'agent_event') {
          try {
            final ev = AgentEvent.fromJson(json.decode(chunk.content));
            if (ev.type == 'narration_delta') {
              // The model's current step, as it is being written.
              if (streamingEnabled) {
                ref.read(streamingNarrationProvider.notifier).state +=
                    ev.content ?? '';
              }
            } else {
              if (ev.type == 'narration') {
                // The step is over and tools follow: its text now lives in
                // the timeline, in order with them.
                ref.read(streamingNarrationProvider.notifier).state = '';
              }
              if (ev.type == 'permission_request') {
                ref.read(agentEventBusProvider).emit(ev);
              }
              final currentEvents = foldAgentEvent(
                  ref.read(streamingAgentEventsProvider), ev);
              _applyBrowserPaneEvent(ref, ev);
              ref.read(streamingAgentEventsProvider.notifier).state =
                  currentEvents;
              finalAgentEvents = currentEvents;
            }
          } catch (e) {
            debugPrint('chat_provider: malformed agent_event SSE chunk: $e');
          }
        } else if (chunk.finishReason == 'browser_frame') {
          try {
            ref.read(browserFrameProvider.notifier).state =
                BrowserFrame.fromJson(json.decode(chunk.content));
          } catch (e) {
            debugPrint('chat_provider: malformed browser_frame SSE chunk: $e');
          }
        } else if (chunk.finishReason == 'memory_used') {
          memoryUsed = int.tryParse(chunk.content) ?? 0;
        } else if (chunk.finishReason == 'generated_image') {
          generatedImagePath = chunk.content;
        } else {
          if (ref.read(streamingStatusProvider).isNotEmpty) _noteStatus('');
          fullReply += chunk.content;
          if (chunk.content.isNotEmpty) {
            // The final answer has arrived; it replaces the live text of
            // the last step, which was showing the same words.
            ref.read(streamingNarrationProvider.notifier).state = '';
          }
          fullThinking += chunk.thinking ?? '';
          if (streamingEnabled) {
            ref.read(streamingContentProvider.notifier).state = fullReply;
            ref.read(streamingThinkingProvider.notifier).state = fullThinking;
          } else {
            _hiddenReply = fullReply;
          }
        }
      }

      // See the matching guard + comment in sendMessage() (BUG-H2).
      if (abandoned()) return true;

      if (_stopped) {
        _stopped = false;
        // Clear synchronously before awaiting — see the matching comment in
        // the CLI branch above. Backend persists the partial (Faz G).
        _clearLiveAnswer();
        await _settleStoppedTurn();
        return true;
      }

      if (!ended &&
          await _recoverLostConnection(abandoned,
              before: current.length, started: started)) {
        return true;
      }
      if (abandoned()) return true;
      if (!ended && !started) {
        lastTurnFailed = true;
        return await _keptAfterFailure(userMsg, abandoned,
            savedBefore: savedBefore, started: false);
      }

      final list = [...(state.valueOrNull ?? <ChatMessage>[])];
      if (fullReply.isNotEmpty ||
          fullThinking.isNotEmpty ||
          finalAgentEvents.isNotEmpty ||
          generatedImagePath != null) {
        list.add(
          ChatMessage(
            role: 'assistant',
            content: fullReply,
            thinking: fullThinking.isNotEmpty ? fullThinking : null,
            routeProvider: modelRoute?.provider ?? '',
            routeModel: modelRoute?.model ?? '',
            timestamp: DateTime.now().toIso8601String().substring(11, 19),
            localOnly: _privateRun,
            imagePath: generatedImagePath,
            memoryUsed: memoryUsed,
            agentEvents: finalAgentEvents.isNotEmpty ? finalAgentEvents : null,
            tokens: finalStats?.completionTokens ?? 0,
            durationSecs: finalStats?.totalDuration ?? 0.0,
            tokensPerSecond: finalStats?.tokensPerSecond ?? 0.0,
          ),
        );
      }
      state = AsyncData(list);

      ref.read(streamingContentProvider.notifier).state = '';
      ref.read(streamingModelRouteProvider.notifier).state = null;
      ref.read(streamingThinkingProvider.notifier).state = '';
      ref.read(streamingAgentEventsProvider.notifier).state = [];
          ref.read(streamingNarrationProvider.notifier).state = '';
      ref.read(streamingStatusProvider.notifier).state = '';

      if (!_privateRun) await refresh(quiet: true);
      ref.invalidate(chatListProvider);
      return true;
    } catch (e) {
      if (abandoned()) return true;
      if (e is! TurnFailedException &&
          await _recoverLostConnection(abandoned,
              before: current.length, started: started)) {
        return true;
      }
      lastTurnFailed = true;
      if (e is! TurnFailedException || !e.wasStopped) {
        ref.read(errorMessageProvider.notifier).state =
            '${L10n.t('error')}: ${L10n.t('file_send_failed')} (${FriendlyError.describeGeneric(e)})';
      }
      _refreshOnEntitlementError(e);
      ref.read(streamingContentProvider.notifier).state = '';
      ref.read(streamingModelRouteProvider.notifier).state = null;
      ref.read(streamingThinkingProvider.notifier).state = '';
      ref.read(streamingAgentEventsProvider.notifier).state = [];
          ref.read(streamingNarrationProvider.notifier).state = '';
      ref.read(streamingStatusProvider.notifier).state = '';
      // See the matching comment in sendMessage()'s catch block: the
      // stream's error chunk is the backend's own terminal message for this
      // turn, already persisted — pull it in now instead of leaving it
      // invisible until the next reload.
      return await _keptAfterFailure(userMsg, abandoned,
          savedBefore: savedBefore, started: started);
    } finally {
      if (identical(_cancelToken, cancelToken)) _cancelToken = null;
      if (!abandoned()) {
        ref.read(isSendingProvider.notifier).state = false;
        _timingEnd();
      }
    }
  }
}

// ─── Error Message ──────────────────────────────────────────────

/// Holds a one-shot error message to display as a snackbar.
/// Cleared after being read.
final errorMessageProvider = StateProvider<String>((ref) => '');

/// The words of a "/forget …" the person just sent. The app shell opens
/// its dialog for them and clears it back to null.
final forgetRequestProvider = StateProvider<String?>((ref) => null);

// ─── Composer Draft ─────────────────────────────────────────────

/// One-shot starter text pushed into the chat input (e.g. from welcome-screen
/// suggestions). The input consumes it, fills the field, then clears it back
/// to null.
final composerDraftProvider = StateProvider<String?>((ref) => null);

/// What is in the composer of a chat and not sent yet: text and one attachment.
class ComposerDraft {
  final String text;
  final String? filePath;
  final Uint8List? fileBytes;
  final String? fileName;

  const ComposerDraft({this.text = '', this.filePath, this.fileBytes, this.fileName});

  bool get isEmpty => text.trim().isEmpty && filePath == null && fileBytes == null;

  /// This draft with [later] after it. There is room for one attachment.
  ComposerDraft before(ComposerDraft later) {
    if (later.isEmpty) return this;
    final file = filePath != null || fileBytes != null ? this : later;
    return ComposerDraft(
      text: [text, later.text].where((t) => t.trim().isNotEmpty).join('\n\n'),
      filePath: file.filePath,
      fileBytes: file.fileBytes,
      fileName: file.fileName,
    );
  }
}

/// One-shot: a message that did not get to its chat (the first value) and goes
/// back into the composer. The input consumes it and clears it back to null.
final composerReturnProvider = StateProvider<(String, ComposerDraft)?>((ref) => null);

/// A message that was written while Memo was still answering. It is sent when the
/// answer is finished and its chat is open.
class QueuedMessage {
  final String chatId;
  final String text;

  /// Written in Incognito: it never goes into an ordinary chat, nor the other way
  /// round.
  final bool private;

  const QueuedMessage({required this.chatId, required this.text, this.private = false});
}

/// The messages that wait, oldest first. Only in memory.
final queuedMessagesProvider = StateProvider<List<QueuedMessage>>((ref) => const []);

/// The unsent drafts of the chats that are not open, by chat id. Only in memory,
/// and never one that was written in Incognito.
final chatDraftsProvider = StateProvider<Map<String, ComposerDraft>>((ref) => const {});
/// Raised to put the cursor into the chat input.
final composerFocusRequestProvider = StateProvider<int>((ref) => 0);

// ─── Incognito Mode ─────────────────────────────────────────────

final incognitoProvider = StateNotifierProvider<IncognitoNotifier, bool>(
  (ref) => IncognitoNotifier(ref),
);

class IncognitoNotifier extends StateNotifier<bool> {
  final Ref _ref;
  // isIncognito lives only in the backend App struct's memory
  // (internal/app/chat.go) — one global flag, no per-client concept, and
  // nothing ever resets it except an explicit toggle (not switching chats,
  // not a page reload). Defaulting this to false and never checking back
  // meant a reloaded/new tab always *displayed* "off" regardless of the
  // backend's real state: if incognito had been left on from an earlier
  // tab, the reloaded UI showed a normal chat title and background while
  // the backend kept diverting every assistant reply in that chat to the
  // incognito-only buffer instead of the visible session history — the
  // reply streamed to screen once, then was gone for good on the next
  // load, with no error and no visible reason. _init() below fetches the
  // real value on startup so the toggle (and the auto-off-on-chat-switch
  // logic in chat_sidebar.dart, which only fires when this state reads
  // true) actually reflects reality instead of silently assuming "off".
  IncognitoNotifier(this._ref) : super(false) {
    _init();
  }

  Future<void> _init() async {
    try {
      state = await _ref.read(apiClientProvider).getIncognito();
    } catch (e) {
      debugPrint('chat: incognito init error: ${FriendlyError.describeGeneric(e)}');
    }
  }

  Future<void> toggle() async {
    // A private answer that is still being written belongs to the mode that is
    // being left.
    if (state) _ref.read(messagesProvider.notifier).stopPrivateStream();
    final previous = state;
    state = !state;
    try {
      await _ref.read(apiClientProvider).toggleIncognito(state);
    } catch (e) {
      debugPrint('chat: incognito toggle error: ${FriendlyError.describeGeneric(e)}');
      state = previous;
      _ref.read(errorMessageProvider.notifier).state =
          L10n.t('incognito_toggle_failed', {'e': FriendlyError.describeGeneric(e)});
    }
  }
}

// ─── Sending State ──────────────────────────────────────────────

/// True when a message is being sent and we're waiting for a reply.
final isSendingProvider = StateProvider<bool>((ref) => false);

// ─── Connection Status (polls every 30s) ────────────────────────

/// Mirrors connectionStatusProvider's local clientId so something outside
/// that provider's own closure (TrayController's real-quit path) can send a
/// graceful unregisterClient goodbye for whichever ID is currently
/// registered, instead of the backend only noticing this GUI is gone once
/// it misses ~3 heartbeats (~90s later).
final currentClientIdProvider = StateProvider<String?>((ref) => null);

final connectionStatusProvider = StreamProvider.autoDispose<bool>((ref) async* {
  var alive = true;
  ref.onDispose(() => alive = false);
  final api = ref.read(apiClientProvider);
  // Registers this GUI with the backend's client registry the first tick
  // it's reachable, then just heartbeats on every tick after — see
  // MemoApiClient.registerClient's doc comment for why. There's no
  // reliable "app is closing" hook on desktop today, so this loop simply
  // stopping (ref.onDispose above) is how the backend eventually notices
  // the GUI is gone: it prunes a client that misses a few heartbeats.
  String? clientId;
  while (alive) {
    // BUG-ONB4: while the gate is up, the backend is reachable (the gate's
    // own poll is talking to it) but won't accept our heartbeat — every
    // register/heartbeat would 401. Report "reachable" (the gate decides
    // what the user must do) and skip the registry traffic entirely.
    if (authGateBlocked(ref.read(authGateProvider).valueOrNull)) {
      yield true;
      clientId = null;
      ref.read(currentClientIdProvider.notifier).state = null;
      await cancellablePause(ref, const Duration(seconds: 5));
      continue;
    }
    try {
      final ok = await api.isAlive();
      yield ok;
      if (!ok) {
        // Unreachable this tick — any previous registration is moot (the
        // backend may have restarted); register fresh once it's back
        // instead of heartbeating a possibly-stale ID.
        clientId = null;
      } else if (clientId == null) {
        clientId = await api.registerClient();
        if (clientId != null) {
          // Fresh registration = a new/reconnected session — the moment a
          // DST transition or timezone relocation since the last connect
          // should be picked up. See MemoApiClient.syncRoutineUtcOffset's
          // doc comment; unawaited on purpose, this must never delay/break
          // the connection-status loop itself.
          unawaited(api.syncRoutineUtcOffset());
        }
      } else {
        await api.heartbeatClient(clientId);
      }
    } catch (e) {
      debugPrint('chat: connectionStatus error: ${FriendlyError.describeGeneric(e)}');
      yield false;
      clientId = null;
    }
    ref.read(currentClientIdProvider.notifier).state = clientId;
    if (!alive) break;
    await cancellablePause(ref, const Duration(seconds: 30));
  }
});
