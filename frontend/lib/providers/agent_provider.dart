import 'dart:async';
import 'package:flutter/foundation.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';

import '../core/l10n.dart';
import '../models/agent.dart';
import 'auth_gate_provider.dart';
import 'chat_provider.dart';
import 'gate_guard.dart';
import '../core/friendly_error.dart';

final agentEnabledProvider =
    StateNotifierProvider<AgentEnabledNotifier, bool>((ref) {
  return AgentEnabledNotifier(ref);
});

class AgentEnabledNotifier extends StateNotifier<bool> {
  final Ref _ref;

  AgentEnabledNotifier(this._ref) : super(true) {
    _init();
  }

  Future<void> _init() async {
    try {
      final enabled = await _ref.read(apiClientProvider).getAgentEnabled();
      // app_shell.dart invalidates this provider the moment the auth gate
      // opens, which disposes *this* notifier while its GET is still in
      // flight. Writing state then throws "Tried to use
      // AgentEnabledNotifier after dispose was called" into the console on
      // every cold start. The replacement notifier runs its own GET, so the
      // dead one just drops its answer.
      if (!mounted) return;
      state = enabled;
    } catch (e) {
      debugPrint('agent: init error: ${FriendlyError.describeGeneric(e)}');
    }
  }

  Future<void> setEnabled(bool enabled) async {
    final previous = state;
    state = enabled;
    try {
      await _ref.read(apiClientProvider).setAgentEnabled(enabled);
    } catch (e) {
      debugPrint('agent: setEnabled error: ${FriendlyError.describeGeneric(e)}');
      if (!mounted) return; // disposed mid-request — see _init
      state = previous;
      _ref.read(errorMessageProvider.notifier).state =
          L10n.t('agent_mode_toggle_error', {'e': FriendlyError.describeGeneric(e)});
    }
  }
}

final onDemandToolsProvider =
    StateNotifierProvider<OnDemandToolsNotifier, bool>((ref) {
  return OnDemandToolsNotifier(ref);
});

class OnDemandToolsNotifier extends StateNotifier<bool> {
  final Ref _ref;

  OnDemandToolsNotifier(this._ref) : super(true) {
    _init();
  }

  Future<void> _init() async {
    try {
      final enabled = await _ref.read(apiClientProvider).getOnDemandTools();
      if (!mounted) return;
      state = enabled;
    } catch (e) {
      debugPrint('agent: onDemandTools init error: ${FriendlyError.describeGeneric(e)}');
    }
  }

  Future<void> setEnabled(bool enabled) async {
    final previous = state;
    state = enabled;
    try {
      await _ref.read(apiClientProvider).setOnDemandTools(enabled);
    } catch (e) {
      debugPrint('agent: setOnDemandTools error: ${FriendlyError.describeGeneric(e)}');
      if (!mounted) return;
      state = previous;
      _ref.read(errorMessageProvider.notifier).state = L10n.t(
          'on_demand_tools_toggle_error', {'e': FriendlyError.describeGeneric(e)});
    }
  }
}

/// How long one agent answer may take, in minutes (0 = no limit).
final agentTurnLimitProvider = FutureProvider.autoDispose<int>((ref) async {
  if (authGateBlocked(ref.watch(authGateProvider).valueOrNull)) return 20;
  return ref.watch(apiClientProvider).getAgentTurnLimit();
});

/// (effective, pinned) Code Mode state for one chat. `effective` is whether
/// the coding preset is active for it; `pinned` is whether the user set that
/// explicitly (vs. the project-chat default).
typedef CodeModeState = ({bool enabled, bool pinned});

final chatCodeModeProvider =
    FutureProvider.family<CodeModeState, String>((ref, chatId) async {
  if (chatId.isEmpty) return (enabled: false, pinned: false);
  // BUG-SCAN8 / BUG-ONB6: this FutureProvider is watched by the Code Mode
  // toggle in _AgentTopBar, which AppShell's IndexedStack builds at cold
  // start — before the auth gate opens. A one-shot 401 there gets cached as
  // an error forever (no retry loop), so the toggle would read "off" for
  // the rest of the session even for a project chat that resolves to on.
  // Mount the safe default instead; app_shell.dart's gate-transition
  // listener re-invalidates this once the gate actually opens.
  if (authGateBlocked(ref.read(authGateProvider).valueOrNull)) {
    return (enabled: false, pinned: false);
  }
  return ref.read(apiClientProvider).getChatCodeMode(chatId);
});

/// (subMode, pinned) Code Mode sub-mode state for one chat. Only meaningful
/// when that chat's [chatCodeModeProvider] `enabled` is true.
typedef CodeSubModeState = ({String subMode, bool pinned});

final chatCodeSubModeProvider =
    FutureProvider.family<CodeSubModeState, String>((ref, chatId) async {
  if (chatId.isEmpty) return (subMode: 'auto', pinned: false);
  // Same BUG-SCAN8/BUG-ONB6 guard as chatCodeModeProvider above.
  if (authGateBlocked(ref.read(authGateProvider).valueOrNull)) {
    return (subMode: 'auto', pinned: false);
  }
  return ref.read(apiClientProvider).getChatCodeSubMode(chatId);
});

/// Order the plan/auto/build cycle advances in — Tab in [ChatInput] and
/// tapping [_CodeSubModeIndicator] (agent_screen.dart) both drive this same
/// sequence, so it's defined once here rather than duplicated.
const List<String> codeSubModeCycle = ['plan', 'auto', 'build'];

/// Returns the sub-mode after `current` in [codeSubModeCycle] (wrapping);
/// an unrecognized `current` starts the cycle from the front.
String nextCodeSubMode(String current) {
  final i = codeSubModeCycle.indexOf(current);
  return codeSubModeCycle[(i + 1) % codeSubModeCycle.length];
}

/// Advances chatId's Code Mode sub-mode to the next one in
/// [codeSubModeCycle] and invalidates [chatCodeSubModeProvider] so watchers
/// pick up the change. Shared by the Tab keybinding (chat_input.dart) and
/// the tap handler on the sub-mode chip (agent_screen.dart) so the two
/// triggers can never drift out of sync with each other.
Future<void> cycleChatCodeSubMode(WidgetRef ref, String chatId) async {
  final current = ref.read(chatCodeSubModeProvider(chatId)).valueOrNull?.subMode ?? 'auto';
  final next = nextCodeSubMode(current);
  await ref.read(apiClientProvider).setChatCodeSubMode(chatId, next);
  ref.invalidate(chatCodeSubModeProvider(chatId));
}

final agentPermissionsProvider =
    AsyncNotifierProvider<AgentPermissionsNotifier, List<AgentPermission>>(
  AgentPermissionsNotifier.new,
);

class AgentPermissionsNotifier extends AsyncNotifier<List<AgentPermission>> {
  @override
  Future<List<AgentPermission>> build() async {
    // BUG-ONB6 (see chat_provider.dart's ChatListNotifier for the full
    // story): a one-shot AsyncNotifier whose single build() attempt landing
    // while the auth gate is still up 401s and gets permanently cached as
    // an error. Mount empty instead; app_shell.dart's gate-transition
    // listener re-invalidates this once the gate actually opens.
    if (authGateBlocked(ref.read(authGateProvider).valueOrNull)) return const [];
    final api = ref.read(apiClientProvider);
    final data = await api.getAgentPermissions();
    return data.map((e) => AgentPermission.fromJson(e)).toList();
  }

  Future<void> refresh() async {
    state = const AsyncLoading();
    state = await AsyncValue.guard(() async {
      final data = await ref.read(apiClientProvider).getAgentPermissions();
      return data.map((e) => AgentPermission.fromJson(e)).toList();
    });
  }

  Future<void> revoke(String id) async {
    try {
      await ref.read(apiClientProvider).revokeAgentPermission(id);
      await refresh();
    } catch (e) {
      debugPrint('agent: revoke error: ${FriendlyError.describeGeneric(e)}');
      ref.read(errorMessageProvider.notifier).state =
          L10n.t('permission_remove_failed', {'e': FriendlyError.describeGeneric(e)});
    }
  }

  Future<void> clearAll() async {
    try {
      await ref.read(apiClientProvider).clearAgentPermissions();
      await refresh();
    } catch (e) {
      debugPrint('agent: clearAll error: ${FriendlyError.describeGeneric(e)}');
      ref.read(errorMessageProvider.notifier).state =
          L10n.t('permission_remove_failed', {'e': FriendlyError.describeGeneric(e)});
    }
  }
}

/// Ids of the permission questions that are on screen right now, kept by
/// PermissionDialog, so that a question found again is not shown twice.
final Set<String> openPermissionRequests = {};

/// A stream controller to broadcast agent events (like permission requests) to the UI.
final agentEventBusProvider = Provider<AgentEventBus>((ref) {
  final bus = AgentEventBus();
  ref.onDispose(() => bus.dispose());
  return bus;
});

class AgentEventBus {
  final _controller = StreamController<AgentEvent>.broadcast();

  Stream<AgentEvent> get stream => _controller.stream;

  void emit(AgentEvent event) {
    _controller.add(event);
  }

  void dispose() {
    _controller.close();
  }
}

final agentEventStreamProvider = StreamProvider<AgentEvent>((ref) {
  return ref.watch(agentEventBusProvider).stream;
});

/// How many permission questions are on screen right now. The tray controller
/// brings a hidden or covered window forward when a new one arrives.
final waitingPermissionsProvider = StateProvider<int>((ref) => 0);

final agentAutoPermissionProvider =
    StateNotifierProvider<AgentAutoPermissionNotifier, bool>((ref) {
  return AgentAutoPermissionNotifier(ref);
});

class AgentAutoPermissionNotifier extends StateNotifier<bool> {
  final Ref _ref;

  AgentAutoPermissionNotifier(this._ref) : super(false) {
    _init();
  }

  Future<void> _init() async {
    try {
      final enabled =
          await _ref.read(apiClientProvider).getAgentAutoPermission();
      // app_shell.dart invalidates this provider the moment the auth gate
      // opens, which disposes *this* notifier while its GET is still in
      // flight — same race AgentEnabledNotifier._init documents above.
      // Writing state then throws "Tried to use AgentAutoPermissionNotifier
      // after dispose was called" into the console on every cold start.
      if (!mounted) return;
      state = enabled;
    } catch (e) {
      debugPrint('agent: auto-permission init error: ${FriendlyError.describeGeneric(e)}');
    }
  }

  Future<void> toggle() async {
    final next = !state;
    state = next;
    try {
      await _ref.read(apiClientProvider).setAgentAutoPermission(next);
    } catch (e) {
      debugPrint('agent: auto-permission toggle error: ${FriendlyError.describeGeneric(e)}');
      if (!mounted) return; // disposed mid-request — see _init
      state = !next;
      _ref.read(errorMessageProvider.notifier).state =
          '${L10n.t('error')}: Otomatik izin değiştirilemedi (${FriendlyError.describeGeneric(e)})';
    }
  }

  Future<void> setEnabled(bool enabled) async {
    final previous = state;
    state = enabled;
    try {
      await _ref.read(apiClientProvider).setAgentAutoPermission(enabled);
    } catch (e) {
      debugPrint('agent: auto-permission set error: ${FriendlyError.describeGeneric(e)}');
      if (!mounted) return; // disposed mid-request — see _init
      state = previous;
      _ref.read(errorMessageProvider.notifier).state =
          '${L10n.t('error')}: Otomatik izin değiştirilemedi (${FriendlyError.describeGeneric(e)})';
    }
  }
}
