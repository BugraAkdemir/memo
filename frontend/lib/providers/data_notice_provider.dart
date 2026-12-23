import 'package:flutter/foundation.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';

import '../core/friendly_error.dart';
import '../models/data_notice.dart';
import 'auth_gate_provider.dart';
import 'chat_provider.dart';
import 'gate_guard.dart';

/// What the backend has to say about damaged or unsaved data. Asked at the start
/// and after every answer (see DataNoticeCard), never on a timer. A backend that
/// cannot answer, or is too old to know the question, has nothing to say.
final dataNoticesProvider = FutureProvider<List<DataNotice>>((ref) async {
  if (authGateBlocked(ref.read(authGateProvider).valueOrNull)) return const [];
  try {
    return await ref.read(apiClientProvider).getNotices();
  } catch (e) {
    debugPrint('notices: ${FriendlyError.describeGeneric(e)}');
    return const [];
  }
});

/// The notices closed in this session. The backend remembers most of them too;
/// "chats are not being saved" comes back with the next start.
final closedNoticesProvider = StateProvider<Set<String>>((ref) => const {});
