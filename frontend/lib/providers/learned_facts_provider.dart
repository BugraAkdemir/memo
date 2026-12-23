import 'dart:async';

import 'package:flutter_riverpod/flutter_riverpod.dart';

import '../models/gpu_info.dart';
import 'chat_provider.dart';

/// Facts Memo picked up by itself while the app was open and the person has
/// not looked at yet; LearnedFactsLine shows those of the open chat.
///
/// Learning happens in the background some time after a reply: seconds with a
/// cloud model, minutes with a small local one that waits until it is idle.
/// So this looks a few times after every turn and then stops.
final learnedFactsProvider =
    NotifierProvider<LearnedFactsNotifier, List<MemorySearchResult>>(
      LearnedFactsNotifier.new,
    );

class LearnedFactsNotifier extends Notifier<List<MemorySearchResult>> {
  static const _lookAfter = [
    Duration(seconds: 4),
    Duration(seconds: 8),
    Duration(seconds: 15),
    Duration(seconds: 30),
    Duration(seconds: 60),
    Duration(seconds: 120),
    Duration(seconds: 120),
  ];

  /// Everything seen so far; null until the first look, which only takes note
  /// of what was there before.
  Set<String>? _seen;
  Timer? _timer;
  int _step = 0;
  bool _disposed = false;

  @override
  List<MemorySearchResult> build() {
    ref.onDispose(() {
      _disposed = true;
      _timer?.cancel();
    });
    // The first message of a new chat: the line appears while it is answered.
    if (ref.read(isSendingProvider)) unawaited(look());
    ref.listen<bool>(isSendingProvider, (previous, sending) {
      _timer?.cancel();
      if (sending) {
        if (_seen == null) unawaited(look());
      } else if (previous == true) {
        _step = 0;
        _scheduleNext();
      }
    });
    return const [];
  }

  void _scheduleNext() {
    if (_step >= _lookAfter.length) return;
    _timer = Timer(_lookAfter[_step++], () async {
      if (await look()) _scheduleNext();
    });
  }

  /// Asks once for new facts. False when there is no point in asking again
  /// (no permission, backend away).
  Future<bool> look() async {
    final List<MemorySearchResult> facts;
    try {
      facts = await ref.read(apiClientProvider).listLearnedFacts();
    } catch (_) {
      return false;
    }
    if (_disposed) return false;
    final seen = _seen;
    if (seen == null) {
      _seen = facts.map((f) => f.id).toSet();
      return true;
    }
    final fresh = facts.where((f) => seen.add(f.id)).toList();
    if (fresh.isNotEmpty) state = [...state, ...fresh.reversed];
    return true;
  }

  void dismiss(Iterable<String> ids) {
    final gone = ids.toSet();
    state = state.where((f) => !gone.contains(f.id)).toList();
  }

  /// Takes a fact back. False when it was gone already.
  Future<bool> undo(String id) async {
    final undone = await ref.read(apiClientProvider).undoLearnedFact(id);
    dismiss([id]);
    return undone;
  }
}
