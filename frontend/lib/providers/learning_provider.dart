import 'package:flutter_riverpod/flutter_riverpod.dart';

import 'auth_gate_provider.dart';
import 'chat_provider.dart';
import 'gate_guard.dart';

/// A learned pattern displayed in the Settings > Learning Profile UI.
class LearnedPattern {
  final String id;
  final String activityType;
  final int peakHour;
  final int peakMinute;
  final int stdDevSeconds;
  final double confidence;
  final List<bool> daysActive;
  final int totalCount;

  const LearnedPattern({
    required this.id,
    required this.activityType,
    required this.peakHour,
    required this.peakMinute,
    required this.stdDevSeconds,
    required this.confidence,
    required this.daysActive,
    required this.totalCount,
  });

  factory LearnedPattern.fromJson(Map<String, dynamic> json) {
    final timeSec = json['time_peak_seconds'] as int? ?? 0;
    return LearnedPattern(
      id: json['id'] as String? ?? '',
      activityType: json['activity_type'] as String? ?? 'unknown',
      peakHour: timeSec ~/ 3600,
      peakMinute: (timeSec % 3600) ~/ 60,
      stdDevSeconds: json['std_dev_seconds'] as int? ?? 0,
      confidence: (json['confidence'] as num?)?.toDouble() ?? 0.0,
      daysActive: (json['days_active'] as List?)
              ?.map((e) => e as bool)
              .toList() ??
          List.filled(7, false),
      totalCount: json['total_count'] as int? ?? 0,
    );
  }

  String get confidencePct => '${(confidence * 100).round()}%';
  String get timeDisplay =>
      '${peakHour.toString().padLeft(2, '0')}:${peakMinute.toString().padLeft(2, '0')}';
  String get stdDisplay {
    if (stdDevSeconds < 120) return '+${stdDevSeconds}s';
    return '+${stdDevSeconds ~/ 60}dk';
  }

  static const dayNames = ['Paz', 'Pzt', 'Sal', 'Car', 'Per', 'Cum', 'Cmt'];
  String get daysDisplay {
    final buf = <String>[];
    final len = daysActive.length < 7 ? daysActive.length : 7;
    for (int i = 0; i < len; i++) {
      if (i < dayNames.length && daysActive[i]) {
        buf.add(dayNames[i]);
      }
    }
    return buf.isEmpty ? '-' : buf.join(' ');
  }
}

/// Proactive learning settings (enabled + level).
final learningSettingsProvider =
    StateNotifierProvider<LearningSettingsNotifier, AsyncValue<Map<String, dynamic>>>((ref) {
  return LearningSettingsNotifier(ref);
});

class LearningSettingsNotifier extends StateNotifier<AsyncValue<Map<String, dynamic>>> {
  final Ref _ref;
  LearningSettingsNotifier(this._ref) : super(const AsyncLoading()) {
    _load();
  }

  Future<void> _load() async {
    // BUG-ONB6-shaped gap: this notifier's build-time fetch had no
    // authGateBlocked guard at all (every sibling in settings_provider.dart
    // does), and it's watched from Setup Wizard Step 4 — one of the very
    // screens the original auth-gate-race bug was discovered on. A 401
    // landing here got cached as AsyncError permanently for the rest of
    // the session; app_shell.dart's gate-transition listener re-invalidates
    // this once the gate actually opens.
    if (authGateBlocked(_ref.read(authGateProvider).valueOrNull)) {
      state = const AsyncData(<String, dynamic>{});
      return;
    }
    try {
      final api = _ref.read(apiClientProvider);
      state = AsyncData(await api.getProactiveSettings());
    } catch (e) {
      state = AsyncError(e, StackTrace.current);
    }
  }

  Future<void> update(bool enabled, String level) async {
    try {
      final api = _ref.read(apiClientProvider);
      await api.setProactiveSettings(enabled, level);
      await _load();
    } catch (e) {
      state = AsyncError(e, StackTrace.current);
    }
  }
}

/// Learned patterns list.
final learningPatternsProvider = FutureProvider<List<LearnedPattern>>((ref) async {
  // Same auth-gate gap as learningSettingsProvider above — a plain
  // FutureProvider has no retry loop, so a 401 here is cached forever.
  if (authGateBlocked(ref.read(authGateProvider).valueOrNull)) return const [];
  final api = ref.read(apiClientProvider);
  final data = await api.getProactivePatterns();
  return data.map((j) => LearnedPattern.fromJson(j)).toList();
});

/// A proactive suggestion awaiting the user's response (see
/// ProactiveSuggestionBanner, widgets/proactive_suggestion_banner.dart).
class PendingProactiveSuggestion {
  final String id;
  final String message;
  final String patternId;
  final String action;

  const PendingProactiveSuggestion({
    required this.id,
    required this.message,
    required this.patternId,
    required this.action,
  });

  factory PendingProactiveSuggestion.fromJson(Map<String, dynamic> json) {
    return PendingProactiveSuggestion(
      id: json['id'] as String? ?? '',
      message: json['message'] as String? ?? '',
      patternId: json['pattern_id'] as String? ?? '',
      action: json['action'] as String? ?? 'suggest',
    );
  }
}

/// Polls for a pending proactive suggestion so it can be surfaced as a
/// banner regardless of which screen is currently active — the backend
/// (proactiveEmit, internal/app/proactive.go) deliberately never writes a
/// suggestion into any chat's message history, since it's a background,
/// timer-driven engine tick with no relationship to whatever chat happens to
/// be open; GetPendingSuggestion (this provider) and the respond endpoint
/// are the only way a desktop user ever sees or answers one.
///
/// Mirrors connectionStatusProvider's poll-loop pattern (chat_provider.dart):
/// autoDispose + a manual "alive" flag flipped by ref.onDispose, rather than
/// a raw Timer, so the loop actually stops once nothing is watching it —
/// see AGENTS.md's IndexedStack polling-leak gotcha.
final pendingProactiveSuggestionProvider =
    StreamProvider.autoDispose<PendingProactiveSuggestion?>((ref) {
  // Watched like in dueRemindersProvider: nothing private stays up at the gate.
  final blocked =
      ref.watch(authGateProvider.select((gate) => authGateBlocked(gate.valueOrNull)));
  if (blocked) return Stream.value(null);
  var alive = true;
  ref.onDispose(() => alive = false);
  final api = ref.read(apiClientProvider);
  Stream<PendingProactiveSuggestion?> poll() async* {
    while (alive) {
      PendingProactiveSuggestion? found;
      try {
        final data = await api.getPendingSuggestion();
        if (data != null) found = PendingProactiveSuggestion.fromJson(data);
      } catch (_) {
        // Nothing to show.
      }
      if (!alive) return;
      yield found;
      if (!alive) return;
      await cancellablePause(ref, const Duration(seconds: 20));
    }
  }

  return poll();
});
