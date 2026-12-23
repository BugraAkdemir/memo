import 'dart:async';
import 'dart:ui' show Locale, PlatformDispatcher;

import 'package:flutter/foundation.dart' show debugPrint, defaultTargetPlatform, kIsWeb, TargetPlatform;
import 'package:flutter_riverpod/flutter_riverpod.dart';

import 'package:shared_preferences/shared_preferences.dart';

import '../core/api_client.dart';
import '../core/appearance.dart';
import '../core/backend_url.dart';
import '../core/l10n.dart';
import '../core/local_session_state.dart';
import '../core/platform_capabilities.dart';
import '../core/system_install.dart';
import '../models/browser_install_progress.dart';
import '../models/dev_gateway.dart';
import '../models/live_mode_config.dart';
import '../models/live_mode_engine_config.dart';
import '../models/minimal_mode_overrides.dart';
import '../models/subscriptions.dart';
import '../models/usage_stats.dart';
import '../models/voice_input.dart';
import 'auth_gate_provider.dart';
import 'chat_provider.dart';
import 'gate_guard.dart';
import '../core/friendly_error.dart';

final prefsProvider = Provider<SharedPreferences>((ref) {
  throw UnimplementedError('Override prefsProvider in main()');
});

class MemorySettings {
  final int topK;
  final double minSimilarity;

  /// Memo picks facts about the person out of conversations by itself.
  final bool learnFacts;

  const MemorySettings({
    required this.topK,
    required this.minSimilarity,
    this.learnFacts = true,
  });

  factory MemorySettings.fromJson(Map<String, dynamic> json) {
    final topKValue = json['top_k'] ?? json['TopK'];
    final minSimilarityValue = json['min_similarity'] ?? json['MinSimilarity'];

    return MemorySettings(
      topK: topKValue is num ? topKValue.toInt() : 5,
      minSimilarity: minSimilarityValue is num
          ? minSimilarityValue.toDouble()
          : 0.1,
      learnFacts: json['auto_fact_extraction'] as bool? ?? true,
    );
  }
}

/// Dream (periodic pinned-facts compression) settings — parsed from the same
/// GET /api/memory/settings response MemorySettings above reads, just
/// different fields on it. Kept as its own model/provider rather than
/// folded into MemorySettings since the Dream tab is a separate settings
/// surface with no need for topK/minSimilarity.
class DreamSettings {
  final bool enabled;
  final int initialDelayMinutes;
  final int intervalHours;

  const DreamSettings({
    required this.enabled,
    required this.initialDelayMinutes,
    required this.intervalHours,
  });

  factory DreamSettings.fromJson(Map<String, dynamic> json) {
    final enabledValue = json['dream_enabled'];
    final delayValue = json['dream_initial_delay_minutes'];
    final intervalValue = json['dream_interval_hours'];
    return DreamSettings(
      enabled: enabledValue is bool ? enabledValue : true,
      initialDelayMinutes: delayValue is num ? delayValue.toInt() : 5,
      intervalHours: intervalValue is num ? intervalValue.toInt() : 24,
    );
  }
}

class LlamaSettings {
  final String engineMode;
  final String binaryPath;
  final int port;
  final double temperature;
  final double topP;
  final int maxTokens;
  final String effortLevel;

  /// Start the local model of the last session when Memo opens.
  final bool chatAutoStart;

  const LlamaSettings({
    required this.engineMode,
    required this.binaryPath,
    required this.port,
    this.temperature = 0.7,
    this.topP = 0.9,
    this.maxTokens = 0,
    this.effortLevel = '',
    this.chatAutoStart = true,
  });

  LlamaSettings copyWith({
    String? engineMode,
    double? temperature,
    double? topP,
    int? maxTokens,
    bool? chatAutoStart,
  }) => LlamaSettings(
    engineMode: engineMode ?? this.engineMode,
    binaryPath: binaryPath,
    port: port,
    temperature: temperature ?? this.temperature,
    topP: topP ?? this.topP,
    maxTokens: maxTokens ?? this.maxTokens,
    effortLevel: effortLevel,
    chatAutoStart: chatAutoStart ?? this.chatAutoStart,
  );

  factory LlamaSettings.fromJson(Map<String, dynamic> json) {
    return LlamaSettings(
      engineMode: json['engine_mode'] ?? 'auto',
      binaryPath: json['binary_path'] ?? '',
      port: json['port'] ?? 8081,
      temperature: (json['temperature'] as num?)?.toDouble() ?? 0.7,
      topP: (json['top_p'] as num?)?.toDouble() ?? 0.9,
      maxTokens: json['max_tokens'] as int? ?? 0,
      effortLevel: json['effort_level'] ?? '',
      chatAutoStart: json['chat_auto_start'] as bool? ?? true,
    );
  }
}

final llamaSettingsProvider =
    AsyncNotifierProvider<LlamaSettingsNotifier, LlamaSettings>(
      LlamaSettingsNotifier.new,
    );

class LlamaSettingsNotifier extends AsyncNotifier<LlamaSettings> {
  @override
  Future<LlamaSettings> build() async {
    // BUG-ONB6 (see chat_provider.dart's ChatListNotifier for the full
    // story): a one-shot AsyncNotifier whose single build() attempt landing
    // while the auth gate is still up 401s and gets permanently cached as
    // an error. Mount safe defaults instead; app_shell.dart's gate-
    // transition listener re-invalidates this once the gate actually opens.
    if (authGateBlocked(ref.read(authGateProvider).valueOrNull)) {
      return LlamaSettings.fromJson(const {});
    }
    final data = await ref.read(apiClientProvider).getLlamaConfig();
    return LlamaSettings.fromJson(data);
  }

  Future<void> save(LlamaSettings settings) async {
    await ref
        .read(apiClientProvider)
        .updateLlamaConfig(
          engineMode: settings.engineMode,
          binaryPath: settings.binaryPath,
          port: settings.port,
          temperature: settings.temperature,
          topP: settings.topP,
          maxTokens: settings.maxTokens,
          effortLevel: settings.effortLevel,
          chatAutoStart: settings.chatAutoStart,
        );
    state = AsyncData(settings);
  }
}

// ─── Setup Complete ─────────────────────────────────────────────

final setupCompleteProvider =
    StateNotifierProvider<SetupCompleteNotifier, bool>((ref) {
      final prefs = ref.read(prefsProvider);
      return SetupCompleteNotifier(ref, prefs);
    });

/// True once the backend has actually answered "is onboarding complete?" in
/// this app session. Until then [setupCompleteProvider] is only the local
/// preference's guess, which on a freshly installed phone is always `false`
/// — showing the setup wizard on that guess is what put the whole wizard in
/// front of users whose server had long been set up. The phone-only gating of
/// the wizard (setup_wizard_view.dart) waits for this.
final onboardingCheckedProvider = StateProvider<bool>((ref) => false);

class SetupCompleteNotifier extends StateNotifier<bool> {
  final Ref _ref;
  final SharedPreferences _prefs;

  // Local SharedPreferences seeds the value instantly (survives a fully
  // offline first paint); _init() below immediately corrects it from the
  // durable backend flag. Local storage is scoped per browser origin/
  // device — a backend reachable from more than one origin (e.g. a LAN IP
  // and a Cloudflare tunnel hostname pointed at the same Memo) never
  // shared this flag between them, so the wizard kept reappearing on
  // every origin that hadn't independently completed it there, even
  // though the backend itself was already fully configured. See
  // config.OnboardingConfig's doc comment on the backend side.
  /// [confirmWithBackend] exists only so widget tests can construct this
  /// without a request: inside testWidgets' fake-async zone Dio's timeout
  /// timers never fire and are reported as leaked pending timers, which
  /// fails any test that merely reads this provider. Production always
  /// leaves it on — the backend flag is the durable one (see above).
  SetupCompleteNotifier(this._ref, this._prefs, {bool confirmWithBackend = true})
      : super(_prefs.getBool('memo_setup_complete') ?? false) {
    if (confirmWithBackend) _init();
  }

  Timer? _retry;

  Future<void> _init() async {
    try {
      final api = _ref.read(apiClientProvider);
      final completed = await api.getOnboardingComplete();
      if (!mounted) return;
      state = completed;
      await _prefs.setBool('memo_setup_complete', completed);
      if (api.lastOnboardingTourSeen == true) {
        await _ref.read(tourSeenProvider.notifier).syncFromBackend(true);
      }
      if (api.lastOnboardingLaunchpadSeen == true) {
        await _ref.read(launchpadSeenProvider.notifier).syncFromBackend(true);
      }
      if (mounted) _ref.read(onboardingCheckedProvider.notifier).state = true;
    } catch (e) {
      debugPrint('setup: onboarding init error: ${FriendlyError.describeGeneric(e)}');
      // On a phone the wizard stays hidden until the server has answered, so
      // a single failed read (server still starting, a flaky mobile link)
      // would leave it hidden for the whole session. Ask again; other
      // platforms keep their one-shot behaviour.
      if ((isMobilePlatform || kIsWeb || partOfSystem) && mounted) {
        _retry?.cancel();
        _retry = Timer(const Duration(seconds: 5), _init);
      }
    }
  }

  @override
  void dispose() {
    _retry?.cancel();
    super.dispose();
  }

  Future<void> completeSetup() async {
    await _prefs.setBool('memo_setup_complete', true);
    if (!(_prefs.getBool('memo_setup_rerun') ?? false)) {
      await _prefs.setBool(firstChatPrefsKey, true);
    }
    // A finished re-run is no longer a re-run.
    await _prefs.remove('memo_setup_rerun');
    await _prefs.remove(setupDraftPrefsKey);
    if (_prefs.getString('memo_locale') == null) {
      // The whole setup was read in this language, so it is the chosen one. Saved
      // like a choice, it also reaches the backend, which writes in it too.
      final read = L10n.locale;
      await _ref.read(localeProvider.notifier).setLocale(read);
    }
    state = true;
    try {
      await _ref.read(apiClientProvider).setOnboardingComplete(true);
    } catch (e) {
      debugPrint('setup: onboarding complete-persist error: ${FriendlyError.describeGeneric(e)}');
    }
  }

  Future<void> resetSetup() async {
    await _prefs.setBool('memo_setup_complete', false);
    // Remembered so the wizard can tell a re-run from a first run and not
    // overwrite the persona and theme the user already chose.
    await _prefs.setBool('memo_setup_rerun', true);
    await _prefs.remove(setupDraftPrefsKey); // from its first page
    state = false;
    try {
      await _ref.read(apiClientProvider).setOnboardingComplete(false);
    } catch (e) {
      debugPrint('setup: onboarding reset-persist error: ${FriendlyError.describeGeneric(e)}');
    }
  }
}

/// Where the app goes when the setup closes.
enum AfterSetup {
  /// The overview of what Memo can do, on the first run.
  launchpad,

  /// Straight into a chat.
  chat,

  /// The page that connects coding agents, for somebody who wants Memo for them.
  agents,
}

final afterSetupProvider = StateProvider<AfterSetup>(
  (ref) => AfterSetup.launchpad,
);

// ─── Launchpad Seen ─────────────────────────────────────────────

final launchpadSeenProvider =
    StateNotifierProvider<LaunchpadSeenNotifier, bool>((ref) {
      final prefs = ref.read(prefsProvider);
      return LaunchpadSeenNotifier(prefs, ref);
    });

class LaunchpadSeenNotifier extends StateNotifier<bool> {
  final SharedPreferences _prefs;
  final Ref? _ref;
  bool _forceShow = false;

  LaunchpadSeenNotifier(this._prefs, [this._ref])
      : super(_prefs.getBool('memo_launchpad_seen') ?? false);

  bool get forceShow => _forceShow;

  Future<void> syncFromBackend(bool seen) async {
    if (!seen || state) return;
    _forceShow = false;
    await _prefs.setBool('memo_launchpad_seen', true);
    state = true;
  }

  Future<void> markSeen() async {
    _forceShow = false;
    await _prefs.setBool('memo_launchpad_seen', true);
    state = true;
    try {
      await _ref?.read(apiClientProvider).setOnboardingFlags(launchpadSeen: true);
    } catch (_) {}
  }

  Future<void> reset() async {
    _forceShow = true;
    await _prefs.setBool('memo_launchpad_seen', false);
    state = false;
    try {
      await _ref?.read(apiClientProvider).setOnboardingFlags(launchpadSeen: false);
    } catch (_) {}
  }
}

// ─── Tour Seen ───────────────────────────────────────────────────

final tourSeenProvider =
    StateNotifierProvider<TourSeenNotifier, bool>((ref) {
      final prefs = ref.read(prefsProvider);
      return TourSeenNotifier(prefs, ref);
    });

class TourSeenNotifier extends StateNotifier<bool> {
  final SharedPreferences _prefs;
  final Ref? _ref;

  TourSeenNotifier(this._prefs, [this._ref])
      : super(_prefs.getBool('memo_tour_seen') ?? false);

  Future<void> syncFromBackend(bool seen) async {
    if (!seen || state) return;
    await _prefs.setBool('memo_tour_seen', true);
    state = true;
  }

  Future<void> markSeen() async {
    await _prefs.setBool('memo_tour_seen', true);
    state = true;
    try {
      await _ref?.read(apiClientProvider).setOnboardingFlags(tourSeen: true);
    } catch (_) {}
  }

  Future<void> resetTour() async {
    await _prefs.setBool('memo_tour_seen', false);
    state = false;
    try {
      await _ref?.read(apiClientProvider).setOnboardingFlags(tourSeen: false);
    } catch (_) {}
  }
}

// ─── System Prompt ──────────────────────────────────────────────

final systemPromptProvider =
    AsyncNotifierProvider<SystemPromptNotifier, String>(
      SystemPromptNotifier.new,
    );

class SystemPromptNotifier extends AsyncNotifier<String> {
  @override
  Future<String> build() async {
    // BUG-ONB6: see LlamaSettingsNotifier's comment above.
    if (authGateBlocked(ref.read(authGateProvider).valueOrNull)) return '';
    return ref.read(apiClientProvider).getSystemPrompt();
  }

  Future<void> save(String prompt) async {
    await ref.read(apiClientProvider).setSystemPrompt(prompt);
    state = AsyncData(prompt);
  }

  Future<void> reset() async {
    await ref.read(apiClientProvider).resetSystemPrompt();
    ref.invalidateSelf();
  }
}

// ─── Incognito Prompt ───────────────────────────────────────────

final incognitoPromptProvider =
    AsyncNotifierProvider<IncognitoPromptNotifier, String>(
      IncognitoPromptNotifier.new,
    );

class IncognitoPromptNotifier extends AsyncNotifier<String> {
  @override
  Future<String> build() async {
    return ref.read(apiClientProvider).getIncognitoPrompt();
  }

  Future<void> save(String prompt) async {
    await ref.read(apiClientProvider).setIncognitoPrompt(prompt);
    state = AsyncData(prompt);
  }
}

// ─── Code Mode Sub-Mode Prompts ─────────────────────────────────
//
// Three separate providers (not a family) — this codebase has no existing
// AsyncNotifierProvider.family precedent, and three small near-identical
// notifiers is less surprising here than introducing that shape for the
// first time over three fixed, known-in-advance sub-modes.

final codePlanPromptProvider =
    AsyncNotifierProvider<CodePlanPromptNotifier, String>(
      CodePlanPromptNotifier.new,
    );

class CodePlanPromptNotifier extends AsyncNotifier<String> {
  @override
  Future<String> build() async {
    if (authGateBlocked(ref.read(authGateProvider).valueOrNull)) return '';
    return ref.read(apiClientProvider).getCodeSubModePrompt('plan');
  }

  Future<void> save(String prompt) async {
    await ref.read(apiClientProvider).setCodeSubModePrompt('plan', prompt);
    state = AsyncData(prompt);
  }

  Future<void> reset() async {
    await ref.read(apiClientProvider).resetCodeSubModePrompt('plan');
    ref.invalidateSelf();
  }
}

final codeAutoPromptProvider =
    AsyncNotifierProvider<CodeAutoPromptNotifier, String>(
      CodeAutoPromptNotifier.new,
    );

class CodeAutoPromptNotifier extends AsyncNotifier<String> {
  @override
  Future<String> build() async {
    if (authGateBlocked(ref.read(authGateProvider).valueOrNull)) return '';
    return ref.read(apiClientProvider).getCodeSubModePrompt('auto');
  }

  Future<void> save(String prompt) async {
    await ref.read(apiClientProvider).setCodeSubModePrompt('auto', prompt);
    state = AsyncData(prompt);
  }

  Future<void> reset() async {
    await ref.read(apiClientProvider).resetCodeSubModePrompt('auto');
    ref.invalidateSelf();
  }
}

final codeBuildPromptProvider =
    AsyncNotifierProvider<CodeBuildPromptNotifier, String>(
      CodeBuildPromptNotifier.new,
    );

class CodeBuildPromptNotifier extends AsyncNotifier<String> {
  @override
  Future<String> build() async {
    if (authGateBlocked(ref.read(authGateProvider).valueOrNull)) return '';
    return ref.read(apiClientProvider).getCodeSubModePrompt('build');
  }

  Future<void> save(String prompt) async {
    await ref.read(apiClientProvider).setCodeSubModePrompt('build', prompt);
    state = AsyncData(prompt);
  }

  Future<void> reset() async {
    await ref.read(apiClientProvider).resetCodeSubModePrompt('build');
    ref.invalidateSelf();
  }
}

final memorySettingsProvider =
    AsyncNotifierProvider<MemorySettingsNotifier, MemorySettings>(
      MemorySettingsNotifier.new,
    );

class MemorySettingsNotifier extends AsyncNotifier<MemorySettings> {
  @override
  Future<MemorySettings> build() async {
    // BUG-ONB6: see LlamaSettingsNotifier's comment above.
    if (authGateBlocked(ref.read(authGateProvider).valueOrNull)) {
      return MemorySettings.fromJson(const {});
    }
    final data = await ref.read(apiClientProvider).getMemorySettings();
    return MemorySettings.fromJson(data);
  }

  Future<void> save({required int topK, required double minSimilarity}) async {
    try {
      await ref
          .read(apiClientProvider)
          .updateMemorySettings(topK: topK, minSimilarity: minSimilarity);
      state = AsyncData(MemorySettings(
        topK: topK,
        minSimilarity: minSimilarity,
        learnFacts: state.valueOrNull?.learnFacts ?? true,
      ));
    } catch (e) {
      ref.read(errorMessageProvider.notifier).state =
          L10n.t('err_memory_settings', {'e': FriendlyError.describeGeneric(e)});
    }
  }

  /// Shows [on] right away and goes back if it could not be saved.
  Future<void> setLearnFacts(bool on) async {
    final before = state.valueOrNull;
    if (before == null || before.learnFacts == on) return;
    MemorySettings withLearn(bool v) => MemorySettings(
      topK: before.topK,
      minSimilarity: before.minSimilarity,
      learnFacts: v,
    );
    state = AsyncData(withLearn(on));
    try {
      await ref.read(apiClientProvider).setFactLearning(on);
    } catch (e) {
      state = AsyncData(withLearn(!on));
      ref.read(errorMessageProvider.notifier).state =
          L10n.t('err_memory_settings', {'e': FriendlyError.describeGeneric(e)});
    }
  }
}

final dreamSettingsProvider =
    AsyncNotifierProvider<DreamSettingsNotifier, DreamSettings>(
      DreamSettingsNotifier.new,
    );

class DreamSettingsNotifier extends AsyncNotifier<DreamSettings> {
  @override
  Future<DreamSettings> build() async {
    if (authGateBlocked(ref.read(authGateProvider).valueOrNull)) {
      return DreamSettings.fromJson(const {});
    }
    final data = await ref.read(apiClientProvider).getMemorySettings();
    return DreamSettings.fromJson(data);
  }

  // Deliberately lets errors propagate (unlike MemorySettingsNotifier.save
  // above, which swallows into errorMessageProvider) — DreamTab shows its
  // own inline save-result feedback, matching most other settings tabs.
  Future<void> save({
    required bool enabled,
    required int initialDelayMinutes,
    required int intervalHours,
  }) async {
    await ref
        .read(apiClientProvider)
        .setDreamSettings(
          enabled: enabled,
          initialDelayMinutes: initialDelayMinutes,
          intervalHours: intervalHours,
        );
    state = AsyncData(
      DreamSettings(
        enabled: enabled,
        initialDelayMinutes: initialDelayMinutes,
        intervalHours: intervalHours,
      ),
    );
  }
}

// ─── Usage stats ──────────────────────────────────────────────────

/// Selected day-range window for the Stats tab (7/30/90) — separate from
/// usageStatsProvider itself so switching it is a plain, synchronous state
/// change; usageStatsProvider.build() reads the current value each time it
/// (re)builds, which ref.invalidate(usageStatsProvider) triggers.
final statsDaysProvider = StateProvider<int>((ref) => 30);

final usageStatsProvider =
    AsyncNotifierProvider<UsageStatsNotifier, UsageStatsSummary>(
      UsageStatsNotifier.new,
    );

class UsageStatsNotifier extends AsyncNotifier<UsageStatsSummary> {
  @override
  Future<UsageStatsSummary> build() async {
    // BUG-ONB6: see LlamaSettingsNotifier's comment above.
    if (authGateBlocked(ref.read(authGateProvider).valueOrNull)) {
      return UsageStatsSummary.fromJson(const {});
    }
    final days = ref.watch(statsDaysProvider);
    return ref.read(apiClientProvider).getUsageStats(days: days);
  }

  Future<void> refresh() async {
    final days = ref.read(statsDaysProvider);
    state = await AsyncValue.guard(
      () => ref.read(apiClientProvider).getUsageStats(days: days),
    );
  }
}

// ─── Dev gateway ──────────────────────────────────────────────────

final devGatewayConfigProvider =
    AsyncNotifierProvider<DevGatewayConfigNotifier, DevGatewayConfig>(
      DevGatewayConfigNotifier.new,
    );

class DevGatewayConfigNotifier extends AsyncNotifier<DevGatewayConfig> {
  @override
  Future<DevGatewayConfig> build() async {
    // BUG-ONB6: see LlamaSettingsNotifier's comment above.
    if (authGateBlocked(ref.read(authGateProvider).valueOrNull)) {
      return const DevGatewayConfig();
    }
    return ref.read(apiClientProvider).getDevGatewayConfig();
  }

  Future<void> save({
    required bool requireAPIKey,
    required bool useMemory,
    required String systemPrompt,
  }) async {
    await ref.read(apiClientProvider).setDevGatewayConfig(
          requireAPIKey: requireAPIKey,
          useMemory: useMemory,
          systemPrompt: systemPrompt,
        );
    state = await AsyncValue.guard(
      () => ref.read(apiClientProvider).getDevGatewayConfig(),
    );
  }

  /// Generates a fresh dev-gateway token, invalidating the previous one —
  /// until now the only way to do this was hand-editing config.yaml.
  Future<void> rotateToken() async {
    await ref.read(apiClientProvider).rotateDevGatewayToken();
    state = await AsyncValue.guard(
      () => ref.read(apiClientProvider).getDevGatewayConfig(),
    );
  }
}

final claudeCodeCLIConnectedProvider =
    AsyncNotifierProvider<ClaudeCodeCLIConnectedNotifier, ClaudeCodeCLIState>(
      ClaudeCodeCLIConnectedNotifier.new,
    );

/// Developer screen's one-click "connect Claude Code CLI" toggle plus its
/// model-override dropdown — see api_client.dart's
/// getClaudeCodeCLIState/setClaudeCodeCLIConnected and
/// internal/app/claudecodecli.go for what actually happens on connect
/// (writes env.ANTHROPIC_BASE_URL/ANTHROPIC_API_KEY and, if a model was
/// picked, the top-level "model" field into the CLI's own
/// ~/.claude/settings.json, CLI-only, never touches a desktop app).
class ClaudeCodeCLIConnectedNotifier extends AsyncNotifier<ClaudeCodeCLIState> {
  @override
  Future<ClaudeCodeCLIState> build() async {
    if (authGateBlocked(ref.read(authGateProvider).valueOrNull)) {
      return const ClaudeCodeCLIState();
    }
    return ref.read(apiClientProvider).getClaudeCodeCLIState();
  }

  Future<void> setConnected(
    bool connect, {
    required String baseUrl,
    String model = '',
  }) async {
    final next = await ref
        .read(apiClientProvider)
        .setClaudeCodeCLIConnected(
          connect: connect,
          baseUrl: baseUrl,
          model: model,
        );
    state = AsyncValue.data(next);
  }
}

// ── Subscriptions (bundled CLIProxyAPI sidecar) ─────────────────────────────

final subscriptionsProvider =
    AsyncNotifierProvider<SubscriptionsNotifier, SubscriptionsState>(
      SubscriptionsNotifier.new,
    );

/// Settings → Subscriptions. Holds the sidecar's state (accounts, models, the
/// sign-in in flight); the widget drives the sign-in dance (start, poll) and
/// this notifier loads state and performs sign-out. Mounted only while that
/// tab is open, but still degrades quietly behind a blocked auth gate like
/// every other settings provider.
class SubscriptionsNotifier extends AsyncNotifier<SubscriptionsState> {
  @override
  Future<SubscriptionsState> build() async {
    if (authGateBlocked(ref.read(authGateProvider).valueOrNull)) {
      return const SubscriptionsState();
    }
    return ref.read(apiClientProvider).getSubscriptions();
  }

  Future<void> reload() async {
    state = await AsyncValue.guard(() => ref.read(apiClientProvider).getSubscriptions());
  }

  Future<void> logout(String provider) async {
    final next = await ref.read(apiClientProvider).logoutSubscription(provider);
    state = AsyncValue.data(next);
  }

  Future<void> recheck(String provider) async {
    final next = await ref.read(apiClientProvider).recheckSubscription(provider);
    state = AsyncValue.data(next);
  }

  Future<void> cancelLogin() async {
    final next = await ref.read(apiClientProvider).cancelSubscriptionLogin();
    state = AsyncValue.data(next);
  }
}

final gatewayModelsProvider = FutureProvider<List<GatewayModel>>((ref) async {
  // BUG-ONB11: same trap as gpuInfoProvider (BUG-ONB5), and missed by the
  // BUG-ONB6 sweep because that audit searched for AsyncNotifier.build()
  // and this is a plain FutureProvider. DeveloperScreen lives in
  // AppShell's IndexedStack, so it is built at app start — its single
  // attempt lands while the auth gate is still up, 401s, and that error
  // is cached forever with no retry loop to recover it. Mount empty
  // instead; app_shell.dart's gate-transition listener refetches.
  if (authGateBlocked(ref.read(authGateProvider).valueOrNull)) return const [];
  return ref.read(apiClientProvider).getGatewayModels();
});

/// Live log of /v1/messages requests, for the Developer screen. Polling is
/// explicitly started/stopped by AppShell based on which NavRail tab is
/// active (same pattern as WhatsAppStatusNotifier) — the Developer screen
/// stays mounted at all times inside the app's IndexedStack, so relying on
/// the widget's own initState/dispose would keep polling even while a
/// different tab is showing.
final gatewayLogsProvider =
    StateNotifierProvider<GatewayLogsNotifier, AsyncValue<List<GatewayLogEntry>>>(
  (ref) => GatewayLogsNotifier(ref.read(apiClientProvider)),
);

class GatewayLogsNotifier extends StateNotifier<AsyncValue<List<GatewayLogEntry>>> {
  final MemoApiClient _api;
  Timer? _pollTimer;

  GatewayLogsNotifier(this._api) : super(const AsyncValue.loading());

  Future<void> _fetch() async {
    try {
      final logs = await _api.getGatewayLogs();
      if (mounted) state = AsyncValue.data(logs);
    } catch (e) {
      if (mounted) state = AsyncValue.error(e, StackTrace.current);
    }
  }

  void startPolling() {
    _pollTimer?.cancel();
    _fetch();
    _pollTimer = Timer.periodic(const Duration(seconds: 2), (_) => _fetch());
  }

  void stopPolling() {
    _pollTimer?.cancel();
    _pollTimer = null;
  }

  @override
  void dispose() {
    _pollTimer?.cancel();
    super.dispose();
  }
}

// ─── Sync ───────────────────────────────────────────────────────

final syncAuthProvider = FutureProvider<bool>((ref) async {
  try {
    return await ref.read(apiClientProvider).checkSyncAuth();
  } catch (e) {
    ref.read(errorMessageProvider.notifier).state =
        L10n.t('err_sync_state', {'e': FriendlyError.describeGeneric(e)});
    return false;
  }
});

final syncAccountProvider = FutureProvider<Map<String, dynamic>>((ref) async {
  try {
    return await ref.read(apiClientProvider).getSyncAccount();
  } catch (e) {
    ref.read(errorMessageProvider.notifier).state =
        L10n.t('err_sync_account', {'e': FriendlyError.describeGeneric(e)});
    return {'authenticated': false};
  }
});

final syncSettingsProvider = FutureProvider<Map<String, dynamic>>((ref) async {
  try {
    return await ref.read(apiClientProvider).getSyncSettings();
  } catch (e) {
    ref.read(errorMessageProvider.notifier).state =
        L10n.t('err_sync_settings', {'e': FriendlyError.describeGeneric(e)});
    return {};
  }
});

// ─── Remote Access ──────────────────────────────────────────────

// Deliberately silent on failure, unlike most of this file's other
// FutureProviders: this one isn't scoped to a screen the user chose to
// open (Remote Access settings has its own explicit fetch/error handling)
// — app_shell.dart's _showSwarmNav() watches it on every rebuild just to
// gate a nav icon, so a dead/unreachable backend used to mean this rethrew
// into errorMessageProvider on every single rebuild, spamming a raw
// exception-dump SnackBar over the *entire* app for as long as the
// backend stayed down. Same quiet-default pattern gpuInfoProvider/
// downloadProgressProvider already use for the same reason.
final remoteAccessProvider = FutureProvider<Map<String, dynamic>>((ref) async {
  // BUG-ONB11 family: another plain FutureProvider read during app start.
  // AppShell's nav rail watches this to decide whether the Swarm tab is
  // visible, so a 401 behind the auth gate used to cache {'enabled': false}
  // for the session — and because that fallback carries no 'beta' key, the
  // nav fell back to the local mirror pref forever, showing Swarm against a
  // backend with beta:false. Returning the same shape here would defeat
  // app_shell's containsKey('beta') check, so stay unresolved instead and
  // let the gate-transition listener refetch.
  if (authGateBlocked(ref.read(authGateProvider).valueOrNull)) {
    return const <String, dynamic>{};
  }
  try {
    return await ref.read(apiClientProvider).getRemoteAccess();
  } catch (e) {
    return {'enabled': false};
  }
});

// ─── Live Mode v2 (Phase 1: top-level selector only) ────────────
// Backend truth only, no local-pref mirror — see AGENTS.md's BUG-ONB
// gotcha family remoteAccessProvider above already documents: a
// SharedPreferences mirror of server-owned state is exactly the class of
// bug that caused Swarm nav to disagree with a live beta:false. Live Mode
// v2 doesn't need a local mirror at all (nothing reads it before the
// first fetch resolves the way betaFeaturesProvider's mirror had to for
// synchronous nav-icon gating), so it isn't introduced here.

final liveModeConfigProvider = FutureProvider<LiveModeConfig>((ref) async {
  if (authGateBlocked(ref.read(authGateProvider).valueOrNull)) {
    return const LiveModeConfig();
  }
  try {
    return await ref.read(apiClientProvider).getLiveModeConfig();
  } catch (e) {
    return const LiveModeConfig();
  }
});

// Per-engine config (API keys, model/voice/base_url) for the four non-local
// engines — Phase 3, see docs/plans/PLAN_live_mode_v2.md §3.
final liveModeEnginesProvider = FutureProvider<List<LiveModeEngineConfig>>((ref) async {
  if (authGateBlocked(ref.read(authGateProvider).valueOrNull)) {
    return const [];
  }
  try {
    return await ref.read(apiClientProvider).getLiveModeEngines();
  } catch (e) {
    return const [];
  }
});

// ─── Memory Enabled ────────────────────────────────────────────

final memoryEnabledProvider =
    AsyncNotifierProvider<MemoryEnabledNotifier, bool>(
      MemoryEnabledNotifier.new,
    );

class MemoryEnabledNotifier extends AsyncNotifier<bool> {
  // Guards against a fast double-tap: toggle() used to read `state` (stale
  // until its own await finished) to compute the next value, so two calls
  // fired before the first one resolved both negated the same starting
  // value and landed on the *same* end state instead of toggling twice —
  // e.g. off→on, off→on again (net: on) instead of the intended net no-op.
  bool _toggling = false;

  @override
  Future<bool> build() async {
    // BUG-ONB6: see LlamaSettingsNotifier's comment above.
    if (authGateBlocked(ref.read(authGateProvider).valueOrNull)) return true;
    return ref.read(apiClientProvider).getMemoryEnabled();
  }

  Future<void> toggle() async {
    if (_toggling) return;
    _toggling = true;
    final current = state.valueOrNull ?? true;
    final next = !current;
    // Optimistic update: applied before the network call, not after, so a
    // second toggle() (once _toggling allows it again) always negates the
    // value this call is actually settling on, not a stale one.
    state = AsyncData(next);
    try {
      await ref.read(apiClientProvider).setMemoryEnabled(next);
    } catch (e) {
      state = AsyncData(current);
      ref.read(errorMessageProvider.notifier).state =
          L10n.t('err_memory_toggle', {'e': FriendlyError.describeGeneric(e)});
    } finally {
      _toggling = false;
    }
  }
}

// ─── Browser Engine ────────────────────────────────────────────

/// Whether a Chromium-family browser engine is installed. No try/catch on
/// purpose, same reasoning as llamaInstalledProvider: a thrown DioException
/// (backend unreachable) must surface as AsyncError, not get coerced into
/// `false` (which would look identical to "genuinely not installed").
final browserInstalledProvider = FutureProvider<bool>((ref) async {
  // BUG-ONB6: see LlamaSettingsNotifier's comment above.
  if (authGateBlocked(ref.read(authGateProvider).valueOrNull)) return false;
  return ref.read(apiClientProvider).getBrowserInstalled();
});

// Adaptive polling, same shape as models_provider.dart's
// downloadProgressProvider: 1s while a download is active, 4s while idle.
// autoDispose so it stops when Settings closes. On the exact false-edge
// transition (was active, now finished with no error) it invalidates
// browserInstalledProvider once so the "Kurulu" checkmark updates without
// polling that endpoint forever afterward.
final browserInstallProgressProvider =
    StreamProvider.autoDispose<BrowserInstallProgress>((ref) async* {
  var alive = true;
  ref.onDispose(() => alive = false);
  final api = ref.read(apiClientProvider);
  var wasActive = false;

  while (alive) {
    if (authGateBlocked(ref.read(authGateProvider).valueOrNull)) {
      yield const BrowserInstallProgress();
      await cancellablePause(ref, const Duration(seconds: 5));
      continue;
    }
    try {
      final progress = await api.getBrowserInstallProgress();
      if (wasActive && !progress.active && progress.error == null) {
        ref.invalidate(browserInstalledProvider);
      }
      wasActive = progress.active;
      yield progress;
      await cancellablePause(ref, Duration(seconds: progress.active ? 1 : 4));
    } catch (e) {
      debugPrint('settings: browserInstallProgress error: ${FriendlyError.describeGeneric(e)}');
      yield const BrowserInstallProgress();
      await cancellablePause(ref, const Duration(seconds: 4));
    }
  }
});

final browserKeepAliveProvider =
    AsyncNotifierProvider<BrowserKeepAliveNotifier, bool>(
      BrowserKeepAliveNotifier.new,
    );

class BrowserKeepAliveNotifier extends AsyncNotifier<bool> {
  // Same double-tap guard as MemoryEnabledNotifier above, same reason.
  bool _toggling = false;

  @override
  Future<bool> build() async {
    // BUG-ONB6: see LlamaSettingsNotifier's comment above.
    if (authGateBlocked(ref.read(authGateProvider).valueOrNull)) return false;
    return ref.read(apiClientProvider).getBrowserKeepAlive();
  }

  Future<void> toggle() async {
    if (_toggling) return;
    _toggling = true;
    final current = state.valueOrNull ?? false;
    final next = !current;
    state = AsyncData(next);
    try {
      await ref.read(apiClientProvider).setBrowserKeepAlive(next);
    } catch (e) {
      state = AsyncData(current);
      ref.read(errorMessageProvider.notifier).state =
          '${L10n.t('error')}: ${FriendlyError.describeGeneric(e)}';
    } finally {
      _toggling = false;
    }
  }
}

// ─── Whisper (STT) Enabled ─────────────────────────────────────
//
// Off by default: it keeps a ~500MB model in memory, and the first time that model
// is downloaded. Unlike most toggles this one does not take effect at once, so the
// notifier follows the backend until voice input is on or has failed.

/// What voice input on this computer is doing, null while that is not known.
/// Written by [WhisperEnabledNotifier].
final voiceInputStatusProvider = StateProvider<VoiceInputStatus?>((ref) => null);

final whisperEnabledProvider =
    AsyncNotifierProvider<WhisperEnabledNotifier, bool>(
      WhisperEnabledNotifier.new,
    );

class WhisperEnabledNotifier extends AsyncNotifier<bool> {
  // See MemoryEnabledNotifier._toggling above — same fast-double-tap race.
  bool _toggling = false;
  bool _following = false;
  bool _alive = true;

  @override
  Future<bool> build() async {
    _alive = true;
    ref.onDispose(() => _alive = false);
    // BUG-ONB6: see LlamaSettingsNotifier's comment above.
    if (authGateBlocked(ref.read(authGateProvider).valueOrNull)) return false;
    final status = await ref.read(apiClientProvider).getVoiceInputStatus();
    if (!_alive) return status.enabled;
    ref.read(voiceInputStatusProvider.notifier).state = status;
    if (status.busy) Future.microtask(follow);
    return status.enabled;
  }

  /// Switches voice input on or off; while its model is being downloaded, off
  /// means stopping that.
  Future<void> toggle() async {
    if (_toggling) return;
    _toggling = true;
    final current = state.valueOrNull ?? false;
    final busy = ref.read(voiceInputStatusProvider)?.busy ?? false;
    try {
      await ref.read(apiClientProvider).setWhisperEnabled(!(current || busy));
      if (_alive) await _refresh();
    } catch (e) {
      if (!_alive) return;
      ref.read(errorMessageProvider.notifier).state =
          L10n.t('err_whisper_toggle', {'e': FriendlyError.describeGeneric(e)});
    } finally {
      _toggling = false;
    }
    if (_alive) unawaited(follow());
  }

  Future<VoiceInputStatus> _refresh() async {
    final status = await ref.read(apiClientProvider).getVoiceInputStatus();
    if (_alive) {
      ref.read(voiceInputStatusProvider.notifier).state = status;
      state = AsyncData(status.enabled);
    }
    return status;
  }

  /// Keeps the status fresh while a download or a start is going on, also when
  /// the settings are closed: the microphone appears when it is done.
  Future<void> follow() async {
    if (_following) return;
    _following = true;
    try {
      while (_alive && (ref.read(voiceInputStatusProvider)?.busy ?? false)) {
        await Future<void>.delayed(const Duration(seconds: 1));
        if (_alive) await _refresh();
      }
    } catch (e) {
      debugPrint('settings: voice input: ${FriendlyError.describeGeneric(e)}');
    } finally {
      _following = false;
    }
  }
}

/// Whether an external speech-to-text provider is switched on. With one, the
/// microphone works although the engine on this computer is off. Read by the
/// message box, so a failure stays silent.
final speechProviderEnabledProvider = FutureProvider<bool>((ref) async {
  if (authGateBlocked(ref.read(authGateProvider).valueOrNull)) return false;
  try {
    return await ref.read(apiClientProvider).hasSpeechProvider();
  } catch (e) {
    debugPrint('settings: speech provider: ${FriendlyError.describeGeneric(e)}');
    return false;
  }
});

// ─── Minimal Mode ──────────────────────────────────────────────
//
// When on, identity/persona/mood/web-search prompt injection is disabled
// entirely — only memory context (if separately enabled, see
// memoryEnabledProvider above) still reaches the model.

final minimalModeProvider =
    AsyncNotifierProvider<MinimalModeNotifier, bool>(
      MinimalModeNotifier.new,
    );

class MinimalModeNotifier extends AsyncNotifier<bool> {
  // See MemoryEnabledNotifier._toggling above — same fast-double-tap race.
  bool _toggling = false;

  @override
  Future<bool> build() async {
    // BUG-ONB6: see LlamaSettingsNotifier's comment above.
    if (authGateBlocked(ref.read(authGateProvider).valueOrNull)) return false;
    return ref.read(apiClientProvider).getMinimalMode();
  }

  Future<void> toggle() async {
    if (_toggling) return;
    _toggling = true;
    final current = state.valueOrNull ?? false;
    final next = !current;
    state = AsyncData(next);
    try {
      await ref.read(apiClientProvider).setMinimalMode(next);
    } catch (e) {
      state = AsyncData(current);
      ref.read(errorMessageProvider.notifier).state =
          L10n.t('err_minimal_mode', {'e': FriendlyError.describeGeneric(e)});
    } finally {
      _toggling = false;
    }
  }
}

// ─── Minimal Mode granular overrides ───────────────────────────
//
// Shown as a dropdown under the Minimal Mode toggle: lets a user keep
// Minimal Mode's overall "strip everything" intent while selectively
// re-enabling one category (e.g. keep ambient proactive nudging off but the
// persona/system prompt on) instead of the only alternative being to turn
// Minimal Mode off entirely and get everything back at once.

final minimalModeOverridesProvider = AsyncNotifierProvider<
    MinimalModeOverridesNotifier, MinimalModeOverrides>(
  MinimalModeOverridesNotifier.new,
);

class MinimalModeOverridesNotifier extends AsyncNotifier<MinimalModeOverrides> {
  // See MemoryEnabledNotifier._toggling above — same fast-double-tap race,
  // one flag shared across all four checkboxes since they save together.
  bool _saving = false;

  @override
  Future<MinimalModeOverrides> build() async {
    // BUG-ONB6: see LlamaSettingsNotifier's comment above.
    if (authGateBlocked(ref.read(authGateProvider).valueOrNull)) {
      return MinimalModeOverrides.allOff;
    }
    return ref.read(apiClientProvider).getMinimalModeOverrides();
  }

  Future<void> save(MinimalModeOverrides next) async {
    if (_saving) return;
    _saving = true;
    final previous = state.valueOrNull ?? MinimalModeOverrides.allOff;
    state = AsyncData(next);
    try {
      await ref.read(apiClientProvider).setMinimalModeOverrides(next);
    } catch (e) {
      state = AsyncData(previous);
      ref.read(errorMessageProvider.notifier).state =
          L10n.t('err_minimal_mode_settings', {'e': FriendlyError.describeGeneric(e)});
    } finally {
      _saving = false;
    }
  }
}

// ─── App Version ────────────────────────────────────────────────

final appVersionProvider = FutureProvider<String>((ref) async {
  try {
    return await ref.read(apiClientProvider).getVersion();
  } catch (e) {
    ref.read(errorMessageProvider.notifier).state =
        L10n.t('err_app_version', {'e': FriendlyError.describeGeneric(e)});
    return 'unknown';
  }
});

// ─── Theme Mode ─────────────────────────────────────────────────

final themeModeProvider = StateNotifierProvider<ThemeModeNotifier, String>(
  (ref) {
    final prefs = ref.read(prefsProvider);
    return ThemeModeNotifier(prefs);
  },
);

class ThemeModeNotifier extends StateNotifier<String> {
  final SharedPreferences _prefs;

  // The Memo of an operating system is light or dark together with the desktop
  // until the person decides otherwise.
  ThemeModeNotifier(this._prefs)
      : super(_prefs.getString('memo_theme_mode') ??
            (partOfSystem ? 'system' : 'light'));

  Future<void> setMode(String mode) async {
    await _prefs.setString('memo_theme_mode', mode);
    state = mode;
  }
}

// ─── Appearance (design, colours, text size) ────────────────────

/// Which design, palette and text size this device uses. Device preferences,
/// like the theme mode: they stay when the backend is replaced (so they are
/// not in `serverCoupledPrefsKeys`).
final appearanceProvider =
    StateNotifierProvider<AppearanceNotifier, Appearance>(
  (ref) => AppearanceNotifier(ref.read(prefsProvider)),
);

class AppearanceNotifier extends StateNotifier<Appearance> {
  AppearanceNotifier(this._prefs)
      : super(Appearance.fromPrefs(
          design: _prefs.getString(_designKey),
          palette: _prefs.getString(_paletteKey),
          textScale: _prefs.getDouble(_textScaleKey),
        ));

  static const _designKey = 'memo_design';
  static const _paletteKey = 'memo_palette';
  static const _textScaleKey = 'memo_text_scale';

  final SharedPreferences _prefs;

  Future<void> setDesign(MemoDesign design) async {
    state = state.withDesign(design);
    await _prefs.setString(_designKey, design.name);
  }

  /// Null goes back to the design's own colours.
  Future<void> setPalette(MemoPalette? palette) async {
    state = state.withPalette(palette);
    if (palette == null) {
      await _prefs.remove(_paletteKey);
    } else {
      await _prefs.setString(_paletteKey, palette.name);
    }
  }

  Future<void> setTextScale(double scale) async {
    state = state.withTextScale(scale);
    await _prefs.setDouble(_textScaleKey, scale);
  }

  Future<void> reset() async {
    state = const Appearance();
    await _prefs.remove(_designKey);
    await _prefs.remove(_paletteKey);
    await _prefs.remove(_textScaleKey);
  }
}

// ─── Streaming Enabled ─────────────────────────────────────────

final streamingEnabledProvider =
    StateNotifierProvider<StreamingEnabledNotifier, bool>(
  (ref) {
    final prefs = ref.read(prefsProvider);
    return StreamingEnabledNotifier(prefs);
  },
);

class StreamingEnabledNotifier extends StateNotifier<bool> {
  final SharedPreferences _prefs;

  StreamingEnabledNotifier(this._prefs)
      : super(_prefs.getBool('memo_streaming') ?? true);

  Future<void> toggle() async {
    final next = !state;
    await _prefs.setBool('memo_streaming', next);
    state = next;
  }
}

// ─── Minimize to Tray ───────────────────────────────────────────

/// Whether closing the main window hides it to the system tray instead of
/// quitting the app — LM-Studio-style "keeps running in the background".
/// On by default on Windows, where people expect a background app to sit in
/// the tray (reported: closing Memo there left no tray icon and its engines
/// running without a window); off by default on Linux and macOS, whose
/// behaviour is unchanged. A saved choice always wins. Desktop-only (see
/// core/tray_controller.dart); reading/writing this pref on web is
/// harmless, it's just never acted on there.
final minimizeToTrayProvider =
    StateNotifierProvider<MinimizeToTrayNotifier, bool>(
  (ref) {
    final prefs = ref.read(prefsProvider);
    return MinimizeToTrayNotifier(prefs);
  },
);

/// The minimize-to-tray default before the person has chosen (see
/// [minimizeToTrayProvider]).
bool get minimizeToTrayDefault => !kIsWeb && defaultTargetPlatform == TargetPlatform.windows;

class MinimizeToTrayNotifier extends StateNotifier<bool> {
  final SharedPreferences _prefs;

  MinimizeToTrayNotifier(this._prefs)
      : super(_prefs.getBool('memo_minimize_to_tray') ?? minimizeToTrayDefault);

  Future<void> setEnabled(bool enabled) async {
    await _prefs.setBool('memo_minimize_to_tray', enabled);
    state = enabled;
  }
}

// ─── Desktop Mascot Skin ─────────────────────────────────────────

/// Which character the desktop mascot renders — a raw 'classic'/'pixel'
/// string (see widgets/memo_mascot.dart's MascotSkinPrefValue extension for
/// the enum on the other side), the same pattern as `memo_theme_mode`.
/// Read once at mascot-window startup (mascot_window.dart), same as
/// `memo_api_base_url` — the mascot window is a separate
/// desktop_multi_window engine with no Riverpod ProviderScope of its own,
/// so it reads SharedPreferences directly rather than watching this
/// provider.
final mascotSkinProvider = StateNotifierProvider<MascotSkinNotifier, String>(
  (ref) {
    final prefs = ref.read(prefsProvider);
    return MascotSkinNotifier(prefs);
  },
);

class MascotSkinNotifier extends StateNotifier<String> {
  final SharedPreferences _prefs;

  MascotSkinNotifier(this._prefs) : super(_prefs.getString('memo_mascot_skin') ?? 'classic');

  Future<void> setSkin(String skin) async {
    await _prefs.setString('memo_mascot_skin', skin);
    state = skin;
  }
}

// ─── Beta Features ─────────────────────────────────────────────

final betaFeaturesProvider = StateNotifierProvider<BetaFeaturesNotifier, bool>(
  (ref) {
    final prefs = ref.read(prefsProvider);
    return BetaFeaturesNotifier(prefs);
  },
);

class BetaFeaturesNotifier extends StateNotifier<bool> {
  final SharedPreferences _prefs;

  BetaFeaturesNotifier(this._prefs)
      : super(_prefs.getBool('memo_beta_features') ?? false);

  Future<void> toggle() async {
    await setEnabled(!state);
  }

  /// Set beta enabled and persist locally. Prefer calling this after a
  /// successful backend `setBeta` so prefs never disagree with `cfg.Beta`.
  Future<void> setEnabled(bool enabled) async {
    await _prefs.setBool('memo_beta_features', enabled);
    state = enabled;
  }
}

/// Whether beta features are on, the way the UI should gate on it: the
/// backend's answer once it has arrived (it owns `cfg.Beta`), the local pref
/// only until then. Testing the key rather than non-null matters:
/// [remoteAccessProvider] swallows its own failure into `{'enabled': false}`,
/// which looks like an answer but carries no `beta` — see the long comment on
/// the Swarm nav in app_shell.dart for the bug that cost.
///
/// Gates the beta-only UI: Swarm, and the browser panel's entry points.
final betaEnabledProvider = Provider<bool>((ref) {
  final ra = ref.watch(remoteAccessProvider).valueOrNull;
  if (ra != null && ra.containsKey('beta')) return ra['beta'] == true;
  return ref.watch(betaFeaturesProvider);
});

// ─── Locale ─────────────────────────────────────────────────────

final localeProvider = StateNotifierProvider<LocaleNotifier, MemoLocale>(
  (ref) {
    final prefs = ref.read(prefsProvider);
    final apiClient = ref.read(apiClientProvider);
    return LocaleNotifier(prefs, apiClient);
  },
);

class LocaleNotifier extends StateNotifier<MemoLocale> {
  final SharedPreferences _prefs;
  final MemoApiClient _apiClient;

  LocaleNotifier(this._prefs, this._apiClient) : super(_initLocale(_prefs));

  static MemoLocale _initLocale(SharedPreferences prefs) {
    final saved = prefs.getString('memo_locale');
    if (saved == null) {
      // Nobody has chosen yet: speak the language of the device (Turkish or
      // English). Not on an installation that was set up before this existed —
      // its owner is used to English, the default until then. Remembered in a
      // key of its own, because "memo_locale" means "the person chose this".
      final follow =
          (prefs.getBool(_followDeviceKey) ?? false) ||
          !(prefs.getBool('memo_setup_complete') ?? false);
      if (follow) {
        unawaited(prefs.setBool(_followDeviceKey, true));
        final locale = localeForDevice(PlatformDispatcher.instance.locale);
        L10n.setLocale(locale);
        return locale;
      }
    }
    final locale = saved == 'tr' ? MemoLocale.tr : MemoLocale.en;
    L10n.setLocale(locale);
    return locale;
  }

  static const _followDeviceKey = 'memo_locale_follows_device';

  static MemoLocale localeForDevice(Locale device) =>
      device.languageCode == 'tr' ? MemoLocale.tr : MemoLocale.en;

  Future<void> setLocale(MemoLocale locale) async {
    await _prefs.setString('memo_locale', locale == MemoLocale.en ? 'en' : 'tr');
    L10n.setLocale(locale);
    state = locale;
    // Best-effort, fire-and-forget: the backend has no locale of its own —
    // this is purely so a second client with no SharedPreferences (the
    // terminal REPL) can follow along. An unreachable backend must never
    // block or fail the GUI's own language switch.
    unawaited(
      _apiClient
          .setUILanguage(locale == MemoLocale.en ? 'en' : 'tr')
          .catchError((_) {}),
    );
  }

  /// Tells the backend a language the person chose here while it could not
  /// hear it (not running, or a version that did not keep one yet). Only a
  /// real choice, and only when the backend has none: the default of a fresh
  /// browser or phone must not decide the language of the terminal, the
  /// Telegram replies and the memory notes.
  Future<void> shareChoiceWithBackend() async {
    final saved = _prefs.getString('memo_locale');
    if (saved == null) return;
    try {
      if ((await _apiClient.getUILanguage()).isNotEmpty) return;
      await _apiClient.setUILanguage(saved == 'tr' ? 'tr' : 'en');
    } catch (_) {
      // Next launch tries again.
    }
  }
}

// ─── Backend URL ────────────────────────────────────────────────

final backendUrlProvider = StateNotifierProvider<BackendUrlNotifier, String>(
  (ref) {
    final prefs = ref.read(prefsProvider);
    return BackendUrlNotifier(prefs);
  },
);

class BackendUrlNotifier extends StateNotifier<String> {
  final SharedPreferences _prefs;

  // Runs whatever was already on disk through normalizeBackendUrl() too —
  // a value saved before that function existed (e.g. a bare "127.0.0.1"
  // with no scheme) would otherwise keep crashing the whole app on every
  // launch forever, since MemoApiClient's Dio instance validates baseUrl
  // eagerly and there's no UI screen reachable before that construction
  // runs.
  BackendUrlNotifier(this._prefs)
      : super(configuredBackendUrl(_prefs.getString('memo_api_base_url') ?? ''));

  Future<void> save(String url) async {
    final trimmed = url.trim();
    if (trimmed.isEmpty) {
      // Reset to default. Goes through normalizeBackendUrl rather than
      // repeating a literal, because the default is platform-dependent:
      // on mobile there is no local backend to fall back to, so it is
      // empty there (see defaultBackendUrl) — hardcoding loopback here
      // would hand a phone an address that can never answer.
      await _prefs.remove('memo_api_base_url');
      clearLaunchBackendUrlOverride();
      state = configuredBackendUrl('');
      return;
    }
    // normalizeBackendUrl adds a scheme/port if missing (e.g. "127.0.0.1"
    // -> "http://127.0.0.1:8090") and strips a trailing slash.
    final normalized = normalizeBackendUrl(trimmed);
    await _prefs.setString('memo_api_base_url', normalized);
    clearLaunchBackendUrlOverride();
    state = configuredBackendUrl(normalized);
  }
}

// ─── Backend Token ──────────────────────────────────────────────
//
// Manual counterpart to apiClientProvider's onRemoteTokenLearned
// (chat_provider.dart): that callback only ever *learns* a token from a
// backend this app spawned itself and later exposed via LAN mode. Pointing
// the Backend URL above at a foreign backend that requires the token from
// the very first request (e.g. a headless `--lan` container) has no such
// bootstrap moment — the token has to be entered by hand at least once.
// Same SharedPreferences key as apiClientProvider's _remoteTokenPrefsKey
// (not imported directly to avoid a chat_provider.dart <-> settings_provider.dart
// cycle — chat_provider.dart already imports this file).
const _backendTokenPrefsKey = 'memo_remote_access_token';

final backendTokenProvider =
    StateNotifierProvider<BackendTokenNotifier, String>((ref) {
  final prefs = ref.read(prefsProvider);
  return BackendTokenNotifier(prefs);
});

class BackendTokenNotifier extends StateNotifier<String> {
  final SharedPreferences _prefs;

  BackendTokenNotifier(this._prefs)
      : super(_prefs.getString(_backendTokenPrefsKey) ?? '');

  Future<void> save(String token) async {
    final trimmed = token.trim();
    if (trimmed.isEmpty) {
      await _prefs.remove(_backendTokenPrefsKey);
      state = '';
    } else {
      await _prefs.setString(_backendTokenPrefsKey, trimmed);
      state = trimmed;
    }
  }
}
