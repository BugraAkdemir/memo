import 'package:flutter/foundation.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';

import '../core/friendly_error.dart';
import '../models/twin_reminders.dart';
import 'auth_gate_provider.dart';
import 'chat_provider.dart';
import 'gate_guard.dart';

/// Polls for briefings, meeting notes and due promises, which used to wait
/// unseen in a tab of the digital twin. Same shape as dueRemindersProvider.
/// An account that is not the owner's gets nothing.
final twinRemindersProvider = StreamProvider.autoDispose<TwinReminders>((ref) {
  // Watched like in dueRemindersProvider: the owner's briefing does not stay up
  // at the gate, nor for the next account, which is refused and gets no answer.
  final blocked =
      ref.watch(authGateProvider.select((gate) => authGateBlocked(gate.valueOrNull)));
  if (blocked) return Stream.value(const TwinReminders());
  var alive = true;
  ref.onDispose(() => alive = false);
  final api = ref.read(apiClientProvider);
  Stream<TwinReminders> poll() async* {
    while (alive) {
      TwinReminders? now;
      try {
        now = TwinReminders.fromJson(await api.getTwinReminders());
      } catch (e) {
        debugPrint('twin reminders: ${FriendlyError.describeGeneric(e)}');
      }
      if (!alive) return;
      if (now != null) yield now;
      if (!alive) return;
      await cancellablePause(ref, const Duration(seconds: 30));
    }
  }

  return poll();
});
