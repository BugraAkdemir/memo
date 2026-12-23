import 'dart:async';

import 'package:dio/dio.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';

import '../core/l10n.dart';
import '../models/task_list.dart';
import 'auth_gate_provider.dart';
import 'chat_provider.dart';
import 'gate_guard.dart';
import '../core/friendly_error.dart';

class TaskListsNotifier extends AsyncNotifier<List<TaskListInfo>> {
  Timer? _pollTimer;

  // Riverpod can rebuild this exact same TaskListsNotifier *instance* (not a
  // fresh one) when taskListsProvider is invalidated — the same reuse
  // MessagesNotifier's own _generation comment (chat_provider.dart) already
  // documents in detail for the identical reason (app_shell.dart's
  // gate-transition ref.invalidate). Without this, a poll's in-flight
  // request that started under the old generation writes its now-stale
  // response into `state` *after* the rebuilt notifier already fetched
  // fresh data, silently reverting it until the next poll tick happens to
  // correct it again. Each build() bumps this; refresh()/_silentRefresh()
  // capture it before their await and skip the write if it no longer
  // matches — see MessagesNotifier for the two-directional footgun a plain
  // disposed-bool would have here instead.
  int _generation = 0;

  @override
  Future<List<TaskListInfo>> build() async {
    _generation++;
    ref.onDispose(stopPolling);
    // BUG-ONB6 (see chat_provider.dart's ChatListNotifier for the full
    // story): a one-shot AsyncNotifier whose single build() attempt landing
    // while the auth gate is still up 401s and gets permanently cached as
    // an error. Mount empty instead; app_shell.dart's gate-transition
    // listener re-invalidates this once the gate actually opens.
    if (authGateBlocked(ref.read(authGateProvider).valueOrNull)) return const [];
    final api = ref.read(apiClientProvider);
    return api.listTaskLists();
  }

  Future<void> refresh() async {
    final gen = _generation;
    state = const AsyncValue.loading();
    final result = await AsyncValue.guard(() async {
      final api = ref.read(apiClientProvider);
      return api.listTaskLists();
    });
    if (gen != _generation) return; // see _generation's doc comment above
    state = result;
  }

  /// Re-fetches without flipping to a loading state first, so a periodic
  /// poll doesn't flash the whole list to a spinner every tick.
  Future<void> _silentRefresh() async {
    final gen = _generation;
    final api = ref.read(apiClientProvider);
    final result = await AsyncValue.guard(() => api.listTaskLists());
    if (gen != _generation) return; // see _generation's doc comment above
    state = result;
  }

  /// The engine runs a task list's items in the background with no push
  /// channel to the frontend, so the Tasks screen would otherwise look
  /// frozen after Start until the user manually hits refresh. Call this
  /// while the screen showing task lists is visible; call [stopPolling]
  /// when it isn't.
  void startPolling() {
    _pollTimer?.cancel();
    _pollTimer = Timer.periodic(const Duration(seconds: 3), (_) => _silentRefresh());
  }

  void stopPolling() {
    _pollTimer?.cancel();
    _pollTimer = null;
  }

  /// Runs [action] and, on failure, surfaces the error via the app-wide
  /// error toast instead of leaving callers with an unhandled Future
  /// rejection (start/stop/retry/delete are all fire-and-forget from the
  /// UI, so this is the only place that reliably sees the error).
  Future<void> _guarded(Future<void> Function() action) async {
    try {
      await action();
      await refresh();
    } catch (e) {
      ref.read(errorMessageProvider.notifier).state = '${L10n.t('error')}: ${FriendlyError.describeGeneric(e)}';
    }
  }

  /// Throws when the backend refuses the list, so that the form can say why and
  /// keep what was typed.
  Future<TaskList> createTaskList(
    String chatId,
    String title,
    List<String> items, {
    String? taskMdPath,
    String? mode,
  }) async {
    final created = await ref.read(apiClientProvider).createTaskList(
        chatId, title, items,
        taskMdPath: taskMdPath, mode: mode);
    await _silentRefresh();
    return created;
  }

  Future<void> deleteTaskList(String id) {
    final api = ref.read(apiClientProvider);
    return _guarded(() => api.deleteTaskList(id));
  }

  Future<void> startTaskList(String id) {
    final api = ref.read(apiClientProvider);
    return _guarded(() => api.startTaskList(id));
  }

  Future<void> stopTaskList(String id) {
    final api = ref.read(apiClientProvider);
    return _guarded(() => api.stopTaskList(id));
  }

  Future<void> retryTaskList(String id) {
    final api = ref.read(apiClientProvider);
    return _guarded(() => api.retryTask(id));
  }
}

final taskListsProvider =
    AsyncNotifierProvider<TaskListsNotifier, List<TaskListInfo>>(
        TaskListsNotifier.new);

/// Live view of every executing task list (v4.4.0). Polls GET
/// /api/tasks/running every 3s while a screen is watching it.
class RunningTasksNotifier extends AsyncNotifier<List<RunningTaskInfo>> {
  Timer? _pollTimer;

  // See TaskListsNotifier's identical field for the full story (same
  // instance-reuse-on-invalidate gotcha MessagesNotifier's _generation
  // comment in chat_provider.dart documents).
  int _generation = 0;

  @override
  Future<List<RunningTaskInfo>> build() async {
    _generation++;
    ref.onDispose(stopPolling);
    if (authGateBlocked(ref.read(authGateProvider).valueOrNull)) return const [];
    final api = ref.read(apiClientProvider);
    return api.listRunningTasks();
  }

  Future<void> _silentRefresh() async {
    final gen = _generation;
    final api = ref.read(apiClientProvider);
    final result = await AsyncValue.guard(() => api.listRunningTasks());
    if (gen != _generation) return; // see TaskListsNotifier for the full story
    state = result;
  }

  void startPolling() {
    _pollTimer?.cancel();
    _pollTimer = Timer.periodic(const Duration(seconds: 3), (_) => _silentRefresh());
  }

  void stopPolling() {
    _pollTimer?.cancel();
    _pollTimer = null;
  }

  /// Asks right away instead of with the next poll. Not ref.invalidate: that
  /// would stop the polling of the screen that is watching.
  Future<void> refresh() => _silentRefresh();

  Future<void> _act(Future<void> Function() action) async {
    try {
      await action();
      await _silentRefresh();
    } catch (e) {
      ref.read(errorMessageProvider.notifier).state =
          '${L10n.t('error')}: ${FriendlyError.describeGeneric(e)}';
    }
  }

  Future<void> pause(String id) =>
      _act(() => ref.read(apiClientProvider).pauseTask(id));
  Future<void> resume(String id) =>
      _act(() => ref.read(apiClientProvider).resumeTask(id));
  Future<void> retry(String id) =>
      _act(() => ref.read(apiClientProvider).retryTask(id));
  Future<void> cancel(String id) =>
      _act(() => ref.read(apiClientProvider).cancelTask(id));
  Future<void> skip(String id) =>
      _act(() => ref.read(apiClientProvider).skipTaskItem(id));

  /// What the backend answered, or null when it did not get the text.
  Future<String?> inject(String id, String text) async {
    try {
      return await ref.read(apiClientProvider).injectTask(id, text);
    } catch (e) {
      ref.read(errorMessageProvider.notifier).state =
          '${L10n.t('error')}: ${FriendlyError.describeGeneric(e)}';
      return null;
    }
  }
}

final runningTasksProvider =
    AsyncNotifierProvider<RunningTasksNotifier, List<RunningTaskInfo>>(
        RunningTasksNotifier.new);

/// Live per-chat Self-Driving state, folded from the GET /api/tasks/events SSE
/// stream (v4.6.0 Faz D). Keyed by chat id; a chat with no running task simply
/// isn't in the map. Owns one long-lived SSE subscription with auto-reconnect.
class ChatTasksNotifier extends StateNotifier<Map<String, ChatTaskState>> {
  ChatTasksNotifier(this._ref) : super(const {}) {
    _connect();
  }

  final Ref _ref;
  StreamSubscription<TaskChatEvent>? _sub;
  CancelToken? _cancel;
  Timer? _retry;
  bool _closed = false;

  void _connect() {
    if (_closed || !mounted) return;
    _retry?.cancel();
    try {
      // While the auth gate is up every request 401s — don't hammer it.
      if (authGateBlocked(_ref.read(authGateProvider).valueOrNull)) {
        _scheduleReconnect();
        return;
      }
      _cancel = CancelToken();
      _sub = _ref
          .read(apiClientProvider)
          .taskEventStream(cancelToken: _cancel)
          .listen(
            _onEvent,
            onError: (Object e) {
              // This account may not see task lists, and will not in three
              // seconds either. The next sign-in asks again (reconnectNow).
              if (!_refused(e)) _scheduleReconnect();
            },
            onDone: _scheduleReconnect,
            cancelOnError: true,
          );
    } catch (_) {
      // Provider/ref torn down mid-callback — stop, don't crash the app.
    }
  }

  /// In the browser the answer comes as text (sse_stream_web.dart).
  static bool _refused(Object e) =>
      e is DioException ? e.response?.statusCode == 403 : '$e'.contains('HTTP 403');

  void _onEvent(TaskChatEvent e) {
    if (!mounted || _closed) return;
    if (e.chatId.isEmpty) return;
    final next = {...state};
    final folded = ChatTaskState.fold(next[e.chatId], e);
    if (folded == null) {
      next.remove(e.chatId);
    } else {
      next[e.chatId] = folded;
    }
    state = next;
  }

  void _scheduleReconnect() {
    _sub?.cancel();
    _sub = null;
    _cancel = null;
    if (_closed || !mounted) return;
    _retry?.cancel();
    _retry = Timer(const Duration(seconds: 3), () {
      if (!_closed && mounted) _connect();
    });
  }

  /// Called from app_shell's centralised auth-gate listener when the gate opens.
  void reconnectNow() {
    if (_closed) return;
    _cancel?.cancel();
    _sub?.cancel();
    _sub = null;
    _retry?.cancel();
    // Another account may be signed in now, one that may not see these tasks.
    // For everybody else Memo starts with what is running.
    state = const {};
    _connect();
  }

  @override
  void dispose() {
    _closed = true;
    _retry?.cancel();
    _cancel?.cancel();
    _sub?.cancel();
    super.dispose();
  }
}

final chatTasksProvider =
    StateNotifierProvider<ChatTasksNotifier, Map<String, ChatTaskState>>(
        (ref) => ChatTasksNotifier(ref));

/// The Self-Driving task bound to [chatId], or null if none is running there.
final chatTaskForProvider = Provider.family<ChatTaskState?, String>(
    (ref, chatId) => ref.watch(chatTasksProvider)[chatId]);
