import 'package:dio/dio.dart';
import 'package:flutter/foundation.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';

import '../core/friendly_error.dart';
import '../models/routine.dart';
import 'auth_gate_provider.dart';
import 'chat_provider.dart';
import 'gate_guard.dart';

/// Polls for the routines the person has not been told about yet: a result that
/// went to no other channel, or a run that failed for good. Same shape as
/// dueRemindersProvider.
final routineNoticesProvider = StreamProvider.autoDispose<List<Routine>>((ref) {
  // Watched like in dueRemindersProvider: nothing private stays up at the gate.
  final blocked =
      ref.watch(authGateProvider.select((gate) => authGateBlocked(gate.valueOrNull)));
  if (blocked) return Stream.value(const []);
  var alive = true;
  ref.onDispose(() => alive = false);
  final api = ref.read(apiClientProvider);
  Stream<List<Routine>> poll() async* {
    while (alive) {
      List<Routine>? found;
      try {
        found = (await api.getRoutineNotices())
            .map(Routine.fromJson)
            .whereType<Routine>()
            .toList();
      } catch (e) {
        // Expected from an account without the routines permission and from an
        // older backend; not worth a line every time.
        final expected =
            e is DioException && [403, 404, 501].contains(e.response?.statusCode);
        if (!expected) debugPrint('routines: ${FriendlyError.describeGeneric(e)}');
      }
      if (!alive) return;
      if (found != null) yield found;
      if (!alive) return;
      await cancellablePause(ref, const Duration(seconds: 30));
    }
  }

  return poll();
});
