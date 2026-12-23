import 'package:flutter/foundation.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';

import '../core/friendly_error.dart';
import '../models/due_reminder.dart';
import 'auth_gate_provider.dart';
import 'chat_provider.dart';
import 'gate_guard.dart';

/// Polls for the calendar reminders to show now. Same shape as
/// pendingProactiveSuggestionProvider: watched by AppShell for the whole
/// session, silent while the auth gate is up or the backend is away.
final dueRemindersProvider = StreamProvider.autoDispose<List<DueReminder>>((ref) {
  // Watched, not read: when the sign-in ends, what was on the screen goes with
  // it, and when it is back the first look does not wait for the next round.
  // Outside the generator, which starts later: the gate would be let go of and
  // begin anew each time.
  final blocked =
      ref.watch(authGateProvider.select((gate) => authGateBlocked(gate.valueOrNull)));
  if (blocked) return Stream.value(const []);
  var alive = true;
  ref.onDispose(() => alive = false);
  final api = ref.read(apiClientProvider);
  Stream<List<DueReminder>> poll() async* {
    while (alive) {
      List<DueReminder>? due;
      try {
        due = (await api.getDueReminders())
            .map(DueReminder.fromJson)
            .whereType<DueReminder>()
            .toList();
      } catch (e) {
        debugPrint('reminders: ${FriendlyError.describeGeneric(e)}');
      }
      if (!alive) return;
      if (due != null) yield due;
      if (!alive) return;
      await cancellablePause(ref, const Duration(seconds: 20));
    }
  }

  return poll();
});
