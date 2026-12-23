import 'package:flutter/foundation.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';

import '../core/friendly_error.dart';
import '../core/l10n.dart';
import 'auth_gate_provider.dart';
import 'chat_provider.dart';
import 'gate_guard.dart';

/// Whether everything Memo does without being asked is paused (suggestions,
/// routines, briefings, automatic replies, Telegram/WhatsApp notifications).
/// Reading it asks nobody; [pausePollProvider] keeps it up to date.
final everythingPausedProvider =
    StateNotifierProvider<PauseNotifier, bool>((ref) => PauseNotifier(ref));

class PauseNotifier extends StateNotifier<bool> {
  final Ref _ref;
  PauseNotifier(this._ref) : super(false);

  Future<void> refresh() async {
    if (authGateBlocked(_ref.read(authGateProvider).valueOrNull)) return;
    try {
      final paused = await _ref.read(apiClientProvider).getEverythingPaused();
      if (mounted) state = paused;
    } catch (e) {
      debugPrint('pause: ${FriendlyError.describeGeneric(e)}');
    }
  }

  Future<void> change(bool paused) async {
    try {
      final now = await _ref.read(apiClientProvider).setEverythingPaused(paused);
      if (mounted) state = now;
    } catch (e) {
      _ref.read(errorMessageProvider.notifier).state =
          L10n.t('pause_failed', {'e': FriendlyError.describeGeneric(e)});
    }
  }
}

/// It can also be switched from Telegram or another device, so the app looks
/// again from time to time. Watched by the strip in AppShell.
final pausePollProvider = StreamProvider.autoDispose<void>((ref) {
  // Outside the generator: its body starts later, and by then AppShell may have
  // replaced this provider already (it does when the auth gate opens).
  var alive = true;
  ref.onDispose(() => alive = false);
  Stream<void> poll() async* {
    while (alive) {
      await ref.read(everythingPausedProvider.notifier).refresh();
      if (!alive) return;
      await cancellablePause(ref, const Duration(seconds: 20));
    }
  }

  return poll();
});
