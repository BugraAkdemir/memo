import 'package:flutter/material.dart';
import 'package:flutter/foundation.dart' show kIsWeb;
import 'package:flutter_riverpod/flutter_riverpod.dart';

import '../core/api_client.dart';
import '../core/friendly_error.dart';
import '../core/l10n.dart';
import '../core/local_session_state.dart';
import '../core/notification_service.dart';
import '../core/platform_capabilities.dart';
import '../core/system_install.dart';
import '../core/theme.dart';
import '../models/curated_models.dart';
import '../models/gpu_info.dart';
import '../models/local_model.dart';
import '../models/persona_presets.dart';
import '../models/provider_config.dart';
import '../providers/auth_gate_provider.dart';
import '../providers/chat_provider.dart';
import '../providers/mail_provider.dart';
import '../providers/models_provider.dart';
import '../providers/provider_provider.dart';
import '../providers/settings_provider.dart';
import 'backend_unreachable_view.dart';
import 'mail_reply_model_picker.dart' show replyWriters;
import 'persona_picker.dart';
import 'provider_config_dialog.dart';
import 'setup/briefing_step.dart';
import 'setup/channels_step.dart';
import 'setup/decision_step.dart';
import 'setup/embedding_step.dart';
import 'setup/local_model_step.dart';
import 'setup/mail_model_step.dart';
import 'setup/mail_step.dart';
import 'setup/memory_step.dart';
import 'setup/privacy_step.dart';
import 'setup/model_store_dialog.dart';
import 'setup/setup_progress.dart';
import 'setup/setup_widgets.dart';
import 'setup/summary_step.dart';
import 'setup/voice_image_step.dart';
import 'settings/tabs/subscriptions_tab.dart';

export 'setup/telemetry_toggle.dart';

class SetupWizardOverlay extends ConsumerWidget {
  const SetupWizardOverlay({super.key});

  @override
  Widget build(BuildContext context, WidgetRef ref) {
    final isSetupComplete = ref.watch(setupCompleteProvider);

    if (isSetupComplete) {
      return SizedBox.shrink();
    }

    if (isMobilePlatform || kIsWeb || partOfSystem) {
      // A phone connects (MobileConnectScreen) and signs in (AuthGateOverlay)
      // before anything else, and the wizard is only for a server that has
      // never been set up. Until the server has actually answered "onboarding
      // complete?", the local preference's `false` is just the default of a
      // fresh install — acting on it is what showed the full wizard against
      // servers that were long since configured. A Memo of the system may have
      // been set up before its window opened for the first time (cli_setup.go).
      final gate = ref.watch(authGateProvider).valueOrNull;
      if ((isMobilePlatform && ref.watch(backendUrlProvider).isEmpty) ||
          gate == null ||
          gate.state != AuthGateState.ok ||
          !ref.watch(onboardingCheckedProvider)) {
        return const SizedBox.shrink();
      }
    }

    return _SetupWizardScreen();
  }
}

class _SetupWizardScreen extends ConsumerStatefulWidget {
  const _SetupWizardScreen();

  @override
  ConsumerState<_SetupWizardScreen> createState() => _SetupWizardScreenState();
}

class _SetupWizardScreenState extends ConsumerState<_SetupWizardScreen> {
  final _nameController = TextEditingController();
  final _customPromptController = TextEditingController();
  bool _notifPermissionGranted = false;
  bool _notifPermissionAsking = false;

  late String _selectedTheme;

  /// True when this run was started again from Settings. The persona is then
  /// only written if the user touched it here, so a custom prompt survives.
  bool _isRerun = false;
  bool _personaTouched = false;
  String _selectedPrompt = personaPresets.first.key;
  bool _customPrompt = false;

  bool _checking = false;
  bool _backendOk = false;
  bool _modelsOk = false;
  int _localModelCount = 0;
  bool _saving = false;

  bool _providerConfigured = false;
  String? _activeProviderName;
  bool _hasEmbeddingModel = false;
  bool _replyModelSet = false;
  bool _briefingOn = false;

  bool _memoryModelDownloading = false;
  String? _memoryModelDownloadError;

  ThemeColors get _colors {
    if (_selectedTheme == 'dark') return MemoTheme.dark;
    if (_selectedTheme == 'light') return MemoTheme.light;
    return MemoTheme.of(context);
  }

  Brightness get _brightness {
    if (_selectedTheme == 'dark') return Brightness.dark;
    if (_selectedTheme == 'light') return Brightness.light;
    return Theme.of(context).brightness;
  }

  String _promptFor(String key) {
    for (final p in personaPresets) {
      if (p.key == key) return p.prompt;
    }
    return personaPresets.first.prompt;
  }

  String get _finalPrompt {
    if (_customPrompt) {
      final text = _customPromptController.text.trim();
      return composePersonaPrompt(
        _nameController.text,
        text.isEmpty ? _promptFor(personaPresets.first.key) : text,
      );
    }
    return composePersonaPrompt(
      _nameController.text,
      _promptFor(_selectedPrompt),
    );
  }

  @override
  void initState() {
    super.initState();
    _isRerun = ref.read(prefsProvider).getBool('memo_setup_rerun') ?? false;
    _selectedTheme = ref.read(themeModeProvider);
    _restoreDraft();
    _checkDiagnostics();
  }

  /// Goes on where a setup was left that Memo was closed in.
  void _restoreDraft() {
    final draft = SetupDraft.decode(
      ref.read(prefsProvider).getString(setupDraftPrefsKey),
    );
    _step = draft.step;
    _pickedConnection = draft.connection;
    _visited.addAll(draft.visited);
    _nameController.text = draft.name;
    _customPromptController.text = draft.customPersona;
    final persona = draft.persona;
    if (persona == null) return;
    _personaTouched = true;
    _customPrompt = persona == 'custom';
    if (!_customPrompt) _selectedPrompt = persona;
  }

  void _saveDraft() {
    final draft = SetupDraft(
      step: _step,
      visited: _visited,
      connection: _pickedConnection,
      name: _nameController.text,
      persona: !_personaTouched
          ? null
          : _customPrompt
          ? 'custom'
          : _selectedPrompt,
      customPersona: _customPromptController.text,
    );
    ref.read(prefsProvider).setString(setupDraftPrefsKey, draft.encode());
  }

  void _touchPersona() {
    _personaTouched = true;
    _saveDraft();
  }

  /// Applied at once, like the language: closing Memo half way keeps it.
  void _pickTheme(String mode) {
    setState(() => _selectedTheme = mode);
    ref.read(themeModeProvider.notifier).setMode(mode);
  }

  @override
  void dispose() {
    _pageScroll.dispose();
    _nameController.dispose();
    _customPromptController.dispose();
    super.dispose();
  }

  Future<void> _checkDiagnostics() async {
    setState(() => _checking = true);
    try {
      final isAlive = await ref.read(apiClientProvider).isAlive();
      _backendOk = isAlive;
      if (isAlive) {
        final models = await ref.read(apiClientProvider).listLocalModels();
        _modelsOk = models.any((m) => !m.isEmbedding);
        _localModelCount = models.where((m) => !m.isEmbedding).length;
        _hasEmbeddingModel = models.any((m) => m.isEmbedding);
        final activeProvider = await ref
            .read(apiClientProvider)
            .getActiveProvider();
        _providerConfigured = activeProvider.isNotEmpty;
        if (activeProvider != (_activeProviderName ?? '')) {
          _providerProblem = null; // that was said about another one
        }
        _activeProviderName = activeProvider.isEmpty ? null : activeProvider;
        try {
          final twin = await ref.read(apiClientProvider).getTwinState();
          _replyModelSet =
              '${twin.replyModel['provider'] ?? ''}'.isNotEmpty &&
              '${twin.replyModel['model'] ?? ''}'.isNotEmpty;
          final briefing = twin.preferences['briefing'];
          _briefingOn = briefing is Map && briefing['morning'] == true;
        } catch (_) {
          _replyModelSet = false;
          _briefingOn = false;
        }
      }
    } catch (_) {
      _backendOk = false;
      _modelsOk = false;
    }
    if (mounted) setState(() => _checking = false);
  }

  /// Asks the OS for notification permission, from a place where the user
  /// can see what it is for.
  ///
  /// Both platforms return the already-granted answer instead of prompting
  /// again, so tapping this twice is harmless. There is no way to *revoke*
  /// it from inside the app — that lives in system settings — so the toggle
  /// only ever moves one way here.
  Future<void> _askNotificationPermission() async {
    if (_notifPermissionAsking) return;
    setState(() => _notifPermissionAsking = true);
    try {
      final granted = await NotificationService.requestPermission();
      if (mounted) setState(() => _notifPermissionGranted = granted);
    } finally {
      if (mounted) setState(() => _notifPermissionAsking = false);
    }
  }

  /// Lets the user skip the local-model download entirely and connect an API
  /// provider instead — the wizard used to only ever offer the local-model
  /// path, forcing a multi-GB download even for someone who just wants to
  /// plug in an OpenAI/Gemini/Claude key. Reuses the same dialog Settings →
  /// Providers uses to add one, and makes what it added the provider in use, so
  /// that the wizard's own "ready" state reflects it immediately.
  Future<void> _connectProvider({String? type}) async {
    try {
      // The dialog picks a free name from this list.
      await ref.read(providerListProvider.future);
    } catch (e) {
      debugPrint('setup: could not read the saved providers: $e');
    }
    if (!mounted) return;

    final name = await showDialog<String>(
      context: context,
      builder: (_) => ProviderConfigDialog(initialType: type),
    );
    if (name == null || !mounted) return;

    ref.invalidate(providerListProvider);
    try {
      await ref.read(apiClientProvider).setActiveProvider(name);
      ref.read(activeProviderTypeProvider.notifier).setActive(name);
      if (mounted) {
        setState(() {
          _providerConfigured = true;
          _activeProviderName = name;
        });
      }
    } catch (_) {
      // Provider was saved either way (updateProvider already succeeded
      // inside the dialog) — activation just didn't confirm; the user can
      // still pick it from the chat top bar's model switcher afterwards.
    }
  }

  /// An API provider covers chat, but memory/RAG only ever runs against the
  /// local embedding model — connecting a provider alone silently leaves
  /// memory permanently off with nothing telling the user why. Offered right
  /// next to the provider button so it's a one-click follow-up instead of a
  /// surprise discovered later.
  /// Opens the Model Store window and re-reads what is installed once it closes.
  Future<void> _openStore() async {
    await showSetupModelStore(context);
    if (mounted) await _checkDiagnostics();
  }

  Future<void> _downloadMemoryModel() async {
    setState(() {
      _memoryModelDownloading = true;
      _memoryModelDownloadError = null;
    });
    try {
      await _downloadCurated(recommendedMemoryModel);
      if (!mounted) return;
      await _waitForDownloadsIdle([recommendedMemoryModel]);
      // Gone from the list means finished or cancelled: only the file says which.
      final models = await ref.read(apiClientProvider).listLocalModels();
      if (mounted) {
        setState(() {
          _memoryModelDownloading = false;
          _hasEmbeddingModel = models.any((m) => m.isEmbedding);
        });
      }
    } catch (e) {
      if (mounted) {
        setState(() {
          _memoryModelDownloading = false;
          _memoryModelDownloadError = FriendlyError.describe(e);
        });
      }
    }
  }

  List<DownloadProgress> get _downloads =>
      ref.read(downloadProgressProvider).valueOrNull ?? const [];

  /// The row of the running memory-model download, null while there is none. It
  /// can have been started before Memo was closed, or on the Models screen.
  DownloadProgress? get _memoryModelProgress => _downloads
      .where((d) => d.running && d.repoId == recommendedMemoryModel.repoId)
      .firstOrNull;

  bool get _fetchingMemoryModel =>
      _memoryModelDownloading || _memoryModelProgress != null;

  /// Starts the one recommended chat model; from there on the download shows up
  /// in the list and is followed like any other.
  Future<void> _downloadChatModel(CuratedModel model) async {
    _pickConnection(setupLocal);
    setState(() {
      _startingChatDownload = true;
      _chatDownloadError = null;
    });
    String? problem;
    try {
      await _downloadCurated(model);
      if (!mounted) return;
      ref.invalidate(downloadProgressProvider);
      await ref.read(downloadProgressProvider.future);
    } catch (e) {
      problem = FriendlyError.describe(e);
    }
    if (!mounted) return;
    setState(() {
      _startingChatDownload = false;
      _chatDownloadError = problem;
    });
  }

  Future<void> _downloadCurated(CuratedModel model) async {
    final api = ref.read(apiClientProvider);
    final files = await api.getModelFiles(model.repoId);
    final file = pickRecommendedFile(files);
    if (file == null) {
      throw Exception('${model.name}: no downloadable file found');
    }
    await api.downloadModel(
      model.repoId,
      file.filename,
      expectedSize: file.size,
    );
  }

  /// The chat model that is being downloaded, else one whose download stopped.
  DownloadProgress? get _chatDownload {
    final chat = _downloads.where(
      (d) => d.isChatModel && (d.running || d.failed),
    );
    return chat.where((d) => d.running).firstOrNull ?? chat.firstOrNull;
  }

  Future<void> _resumeChatDownload(DownloadProgress d) => _changeDownload(
    (api) => api.downloadModel(d.repoId, d.filename, expectedSize: d.totalBytes),
  );

  Future<void> _cancelChatDownload(DownloadProgress d) =>
      _changeDownload((api) => api.cancelDownload(d.repoId, d.filename));

  Future<void> _changeDownload(
    Future<void> Function(MemoApiClient api) change,
  ) async {
    try {
      await change(ref.read(apiClientProvider));
    } catch (e) {
      if (mounted) {
        ScaffoldMessenger.of(context).showSnackBar(
          SnackBar(
            content: Text(
              L10n.t('download_failed_e', {
                'e': FriendlyError.describeGeneric(e),
              }),
            ),
          ),
        );
      }
    }
    if (mounted) ref.invalidate(downloadProgressProvider);
  }

  /// Polls until none of [models]' downloads are still active. A download no
  /// longer present in the backend's list has already finished successfully
  /// (the backend prunes completed entries after a few seconds).
  Future<void> _waitForDownloadsIdle(List<CuratedModel> models) async {
    final api = ref.read(apiClientProvider);
    final repoIds = models.map((m) => m.repoId).toSet();
    while (true) {
      final progress = await api.getDownloadProgress();
      final relevant = progress
          .where((p) => repoIds.contains(p.repoId))
          .toList();
      for (final p in relevant) {
        // Already a sentence in the interface language.
        if (p.failed) throw WordedException(p.error!);
      }
      if (relevant.every((p) => !p.active)) return;
      await Future.delayed(const Duration(seconds: 1));
    }
  }

  /// Leaves a re-run without finishing it. What was changed on its pages stays,
  /// as it would in Settings; the persona is only written at the end.
  Future<void> _cancelRerun() async {
    setState(() => _saving = true);
    await ref.read(setupCompleteProvider.notifier).completeSetup();
    if (mounted) setState(() => _saving = false);
  }

  /// Ends the setup. [early] is the way out before the last page.
  Future<void> _saveSetup({bool early = false}) async {
    setState(() => _saving = true);
    try {
      if (!_isRerun || _personaTouched) {
        await ref.read(systemPromptProvider.notifier).save(_finalPrompt);
      }
      await ref.read(themeModeProvider.notifier).setMode(_selectedTheme);
      if (!_providerConfigured && _localModelCount > 0) {
        // "Ready to chat" must be true: have the downloaded model started.
        try {
          await ref.read(apiClientProvider).setActiveProvider('');
          ref.invalidate(modelStatusProvider);
        } catch (e) {
          // The first message starts it as well.
          debugPrint('setup: could not start the local model: $e');
        }
      }
      if (!_hasEmbeddingModel &&
          !_fetchingMemoryModel &&
          (!early || _visited.contains(SetupStepId.embedding))) {
        // The memory step was left without a model: that is the answer. Without
        // this Memo would fetch it in the background all the same, which is what
        // should happen for somebody who never got to that page.
        try {
          await ref.read(apiClientProvider).stopEmbeddingModel();
        } catch (e) {
          debugPrint('setup: could not save that memory has no model: $e');
        }
      }
      if (_agentsOnly) {
        ref.read(afterSetupProvider.notifier).state = AfterSetup.agents;
      } else if (early && !_isRerun) {
        ref.read(afterSetupProvider.notifier).state = AfterSetup.chat;
      }
      await ref.read(setupCompleteProvider.notifier).completeSetup();
    } catch (e) {
      if (mounted) {
        ScaffoldMessenger.of(context).showSnackBar(
          SnackBar(
            content: Text('${L10n.t('error')}: ${FriendlyError.describe(e)}'),
          ),
        );
      }
    } finally {
      if (mounted) setState(() => _saving = false);
    }
  }

  /// What the wizard knows about the app right now.
  SetupSnapshot _snapshotFor(int mailAccounts) => SetupSnapshot(
    hasActiveProvider: _providerConfigured,
    localChatModels: _localModelCount,
    hasEmbeddingModel: _hasEmbeddingModel,
    mailAccounts: mailAccounts,
    mailReplyModelSet: _replyModelSet,
    replyWriterAvailable: replyWriters(
      ref.watch(providerListProvider).valueOrNull,
    ).isNotEmpty,
    briefingOn: _briefingOn,
    chatModelDownloading: _chatDownload?.running ?? false,
    embeddingDownloading: _fetchingMemoryModel,
    agentsOnly: _agentsOnly,
  );

  /// Steps that have a page. The rules know them all (setup_progress.dart); the
  /// rest join as their pages are built.
  static const _implemented = {
    SetupStepId.languageTheme,
    SetupStepId.model,
    SetupStepId.embedding,
    SetupStepId.persona,
    SetupStepId.mail,
    SetupStepId.mailModel,
    SetupStepId.decision,
    SetupStepId.memory,
    SetupStepId.voiceImage,
    SetupStepId.channels,
    SetupStepId.briefing,
    SetupStepId.permissions,
    SetupStepId.summary,
  };

  /// The pages to show now: the reply-model page only exists while a mail
  /// account is connected.
  List<SetupStepId> _stepsFor(SetupSnapshot s) => [
    for (final id in visibleSteps(s))
      if (_implemented.contains(id) && id != _asked) id,
  ];

  /// The page whose questions the setup of the system has already asked.
  final SetupStepId? _asked = partOfSystem
      ? SetupStepId.languageTheme
      : null;
  late final SetupStepId _first = _asked == null
      ? SetupStepId.languageTheme
      : SetupStepId.model;

  /// Steps the user has opened.
  late final Set<SetupStepId> _visited = {_first};

  /// The open step. Not a page number: pages come and go with a mail account.
  late SetupStepId _step = _first;

  /// The way to a model the person picked, see [_connectionFor].
  String? _pickedConnection;
  bool _startingChatDownload = false;
  String? _chatDownloadError;
  bool _connectingSubscription = false;
  String? _subscriptionError;

  /// How the last try of the provider in use went: null = not tried, '' = it
  /// answered, otherwise why it did not.
  String? _providerProblem;
  bool _checkingProvider = false;
  final _pageScroll = ScrollController();

  /// Which of [steps] is open. A step without a page at the moment (the reply
  /// model, while no mail account is known) falls back to the one before it.
  int _pageOf(List<SetupStepId> steps) {
    for (var i = setupStepOrder.indexOf(_step); i >= 0; i--) {
      final page = steps.indexOf(setupStepOrder[i]);
      if (page >= 0) return page;
    }
    return 0;
  }

  void _goTo(SetupStepId step) {
    setState(() {
      _step = step;
      _visited.add(step);
    });
    _saveDraft();
    if (_pageScroll.hasClients) _pageScroll.jumpTo(0);
    if (step == SetupStepId.summary) _checkDiagnostics();
  }

  bool get _hasModel => _providerConfigured || _localModelCount > 0;

  bool get _agentsOnly => _pickedConnection == setupAgents && !_hasModel;

  void _pickConnection(String connection) {
    setState(() => _pickedConnection = connection);
    _saveDraft();
  }

  /// The way to a model that suits this computer, null while the hardware is not
  /// known.
  String? _recommendedConnection(GPUInfo gpu) => !hardwareKnown(gpu)
      ? null
      : localAnswersWell(gpu)
      ? setupLocal
      : setupApi;

  /// The one that is open: what was picked, else what is in use already, else
  /// what suits this computer.
  String _connectionFor(GPUInfo gpu) =>
      _pickedConnection ??
      (_activeProviderName == 'Subscriptions'
          ? setupSubscriptions
          : _providerConfigured
          ? setupApi
          : _localModelCount > 0 || _chatDownload != null
          ? setupLocal
          : _recommendedConnection(gpu) ?? setupLocal);

  /// The list of steps for windows without room for it at the side.
  Future<void> _showSteps(
    BuildContext context,
    List<SetupStepId> steps,
    Widget Function(int page, VoidCallback onTap) tileOf,
  ) async {
    final step = await showModalBottomSheet<SetupStepId>(
      context: context,
      backgroundColor: _colors.bgPanel,
      isScrollControlled: true,
      useSafeArea: true,
      builder: (sheet) => ConstrainedBox(
        constraints: BoxConstraints(
          maxHeight: MediaQuery.sizeOf(sheet).height * 0.8,
        ),
        child: ListView(
          shrinkWrap: true,
          padding: const EdgeInsets.all(12),
          children: [
            for (var i = 0; i < steps.length; i++)
              tileOf(i, () => Navigator.of(sheet).pop(steps[i])),
          ],
        ),
      ),
    );
    if (step != null && mounted) _goTo(step);
  }

  @override
  Widget build(BuildContext context) {
    final c = _colors;
    // Followed on every page, so that the wizard moves on by itself when a
    // download that was started here is through.
    ref.watch(downloadProgressProvider);
    ref.listen<AsyncValue<List<DownloadProgress>>>(downloadProgressProvider, (
      before,
      now,
    ) {
      Set<String> running(AsyncValue<List<DownloadProgress>>? v) => {
        for (final d in v?.valueOrNull ?? const <DownloadProgress>[])
          if (d.running) '${d.repoId}/${d.filename}',
      };
      // Finished or cancelled: only the installed files say which.
      if (running(before).difference(running(now)).isNotEmpty) {
        _checkDiagnostics();
      }
    });
    return Theme(
      data: Theme.of(context).copyWith(
        brightness: _brightness,
        extensions: [c],
        colorScheme: ColorScheme.fromSeed(
          seedColor: MemoTheme.accent,
          brightness: _brightness,
          primary: MemoTheme.accent,
          onPrimary: c.textInverse,
          surface: c.bgPanel,
          onSurface: c.textMain,
        ),
      ),
      child: LayoutBuilder(
        builder: (context, constraints) {
          final wide =
              constraints.maxWidth >= 800 && constraints.maxHeight >= 680;
          final narrow = constraints.maxWidth < 560;
          // Which step each page is, so required steps can be judged from the
          // real state (setup_progress.dart) instead of the page number.
          final snapshot = _snapshotFor(
            ref.watch(mailAccountsProvider).valueOrNull?.length ?? 0,
          );
          final pageSteps = _stepsFor(snapshot);
          final page = _pageOf(pageSteps);
          final lastPage = page == pageSteps.length - 1;
          final missing = missingRequiredSteps(snapshot);
          final canFinish = canFinishSetup(snapshot);
          // As soon as something can answer, nobody has to read the other pages.
          final offerFinish =
              !lastPage &&
              canFinish &&
              (!_providerConfigured || (_providerProblem ?? '').isEmpty);
          // A required step must be done before moving past it.
          final blocksNext = blocksNextStep(pageSteps[page], snapshot);
          // Warn about a required step only once the user has reached it, so the
          // list does not open with an alarm; before that the * is enough.
          bool needsAttention(int i) =>
              i <= page && blocksNextStep(pageSteps[i], snapshot);
          String labelOf(SetupStepId id) => L10n.t(switch (id) {
            SetupStepId.languageTheme => 'setup_step_language_theme',
            SetupStepId.model => 'setup_step_model',
            SetupStepId.embedding => 'setup_step_embedding',
            SetupStepId.persona => 'setup_step_persona',
            SetupStepId.mail => 'setup_step_mail',
            SetupStepId.mailModel => 'setup_step_mail_model',
            SetupStepId.decision => 'setup_step_decision',
            SetupStepId.voiceImage => 'setup_step_voice_image',
            SetupStepId.channels => 'setup_step_channels',
            SetupStepId.briefing => 'setup_step_briefing',
            SetupStepId.permissions => 'setup_step_permissions',
            SetupStepId.memory => 'setup_step_preferences',
            _ => 'setup_step_check',
          });
          final baseLabels = [for (final id in pageSteps) labelOf(id)];
          // A trailing * marks what cannot be skipped.
          final labels = [
            for (var i = 0; i < baseLabels.length; i++)
              requiredSteps(snapshot).contains(pageSteps[i])
                  ? '${baseLabels[i]} *'
                  : baseLabels[i],
          ];
          Widget stepTile(int i, VoidCallback onTap) => Padding(
            padding: const EdgeInsets.only(bottom: 8),
            child: ListTile(
              key: ValueKey('setup_step_${pageSteps[i].name}'),
              contentPadding: const EdgeInsets.symmetric(horizontal: 8),
              shape: RoundedRectangleBorder(
                borderRadius: BorderRadius.circular(10),
              ),
              selected: i == page,
              selectedTileColor: MemoTheme.accent.withValues(alpha: .12),
              leading: Icon(
                needsAttention(i)
                    ? Icons.error_outline
                    : switch (summaryStateOf(
                        pageSteps[i],
                        snapshot,
                        _visited,
                      )) {
                        SetupSummaryState.done ||
                        SetupSummaryState.reviewed => Icons.check_circle_outline,
                        SetupSummaryState.downloading =>
                          Icons.downloading_rounded,
                        SetupSummaryState.skipped when i < page =>
                          Icons.remove_circle_outline,
                        _ => Icons.circle_outlined,
                      },
                color: needsAttention(i)
                    ? MemoTheme.warningOrange
                    : i == page
                    ? MemoTheme.accent
                    : c.textDim,
                size: 20,
              ),
              title: Text(
                labels[i],
                style: TextStyle(
                  fontSize: 13,
                  fontWeight: i == page ? FontWeight.w600 : FontWeight.w400,
                  color: i == page ? c.textMain : c.textDim,
                ),
              ),
              onTap: _saving ? null : onTap,
            ),
          );
          final builders = <SetupStepId, Widget Function()>{
            SetupStepId.languageTheme: () => SetupPage(
              title: L10n.t('setup_step_language_theme'),
              color: c,
              child: Builder(
                builder: (context) {
                  final languageCard = SetupCard(
                    color: c,
                    child: Column(
                      crossAxisAlignment: CrossAxisAlignment.start,
                      children: [
                        SetupLabel(text: L10n.t('language'), color: c),
                        SizedBox(height: 10),
                        SetupPill(
                          label: L10n.t('language_tr'),
                          selected: L10n.locale == MemoLocale.tr,
                          accent: MemoTheme.accent,
                          color: c,
                          onTap: () => setState(() {
                            ref
                                .read(localeProvider.notifier)
                                .setLocale(MemoLocale.tr);
                          }),
                        ),
                        SizedBox(height: 6),
                        SetupPill(
                          label: L10n.t('language_en'),
                          selected: L10n.locale == MemoLocale.en,
                          accent: MemoTheme.accent,
                          color: c,
                          onTap: () => setState(() {
                            ref
                                .read(localeProvider.notifier)
                                .setLocale(MemoLocale.en);
                          }),
                        ),
                      ],
                    ),
                  );
                  final themeCard = SetupCard(
                    color: c,
                    child: Column(
                      crossAxisAlignment: CrossAxisAlignment.start,
                      children: [
                        SetupLabel(text: L10n.t('theme'), color: c),
                        SizedBox(height: 10),
                        SetupPill(
                          label: L10n.t('theme_dark'),
                          selected: _selectedTheme == 'dark',
                          accent: MemoTheme.accent,
                          color: c,
                          onTap: () => _pickTheme('dark'),
                        ),
                        SizedBox(height: 6),
                        SetupPill(
                          label: L10n.t('theme_light'),
                          selected: _selectedTheme == 'light',
                          accent: MemoTheme.accent,
                          color: c,
                          onTap: () => _pickTheme('light'),
                        ),
                        SizedBox(height: 6),
                        SetupPill(
                          label: L10n.t('theme_system'),
                          selected: _selectedTheme == 'system',
                          accent: MemoTheme.accent,
                          color: c,
                          onTap: () => _pickTheme('system'),
                        ),
                      ],
                    ),
                  );

                  return Column(
                    crossAxisAlignment: CrossAxisAlignment.stretch,
                    children: [
                      if (narrow) ...[
                        languageCard,
                        SizedBox(height: 12),
                        themeCard,
                      ] else
                        Row(
                          crossAxisAlignment: CrossAxisAlignment.start,
                          children: [
                            Expanded(child: languageCard),
                            SizedBox(width: 12),
                            Expanded(child: themeCard),
                          ],
                        ),
                      // A phone and a browser already are at the right Memo.
                      if (!isMobilePlatform && !kIsWeb) ...[
                        const SizedBox(height: 16),
                        Align(
                          alignment: Alignment.centerLeft,
                          child: TextButton.icon(
                            key: const Key('setup_other_server'),
                            onPressed: () => showDialog<void>(
                              context: context,
                              builder: (_) => ChangeServerDialog(
                                title: L10n.t('auth_gate_join_remote'),
                              ),
                            ),
                            icon: const Icon(Icons.lan_outlined, size: 18),
                            label: Text(L10n.t('setup_other_server')),
                          ),
                        ),
                      ],
                    ],
                  );
                },
              ),
            ),
            SetupStepId.model: () => SetupPage(
              title: L10n.t('setup_step_model'),
              subtitle: L10n.t('setup_connection_intro'),
              color: c,
              child: _buildConnection(c),
            ),
            SetupStepId.embedding: () => SetupPage(
              title: L10n.t('setup_step_embedding'),
              subtitle: L10n.t('setup_embedding_desc'),
              color: c,
              child: SetupEmbeddingStep(
                color: c,
                hasModel: _hasEmbeddingModel,
                downloading: _fetchingMemoryModel,
                progress: _memoryModelProgress,
                error: _memoryModelDownloadError,
                onDownloadRecommended: _downloadMemoryModel,
                onOpenStore: _openStore,
              ),
            ),
            SetupStepId.persona: () => SetupPage(
              title: L10n.t('setup_step_persona'),
              subtitle: L10n.t('setup_step_persona_desc'),
              color: c,
              child: PersonaPicker(
                selectedKey: _customPrompt ? 'custom' : _selectedPrompt,
                nameController: _nameController,
                customController: _customPromptController,
                onSelect: (key) => setState(() {
                  if (key == 'custom') {
                    _customPrompt = true;
                  } else {
                    _customPrompt = false;
                    _selectedPrompt = key;
                  }
                  _touchPersona();
                }),
                onNameChanged: (_) => _touchPersona(),
                onCustomTextChanged: (_) => _touchPersona(),
              ),
            ),
            SetupStepId.mail: () => SetupPage(
              title: L10n.t('setup_step_mail'),
              subtitle: L10n.t('setup_step_mail_desc'),
              color: c,
              child: SetupMailStep(color: c),
            ),
            SetupStepId.mailModel: () => SetupPage(
              title: L10n.t('setup_step_mail_model'),
              subtitle: L10n.t('setup_step_mail_model_desc'),
              color: c,
              child: SetupMailModelStep(
                color: c,
                modelSet: _replyModelSet,
                available: snapshot.replyWriterAvailable,
                onModelChanged: (v) => setState(() => _replyModelSet = v),
              ),
            ),
            SetupStepId.decision: () => SetupPage(
              title: L10n.t('setup_step_decision'),
              subtitle: L10n.t('setup_step_decision_desc'),
              color: c,
              child: SetupDecisionStep(
                color: c,
                mailConnected: snapshot.hasMail,
              ),
            ),
            SetupStepId.memory: () => SetupPage(
              title: L10n.t('setup_step_preferences'),
              subtitle: L10n.t('setup_step_preferences_desc'),
              color: c,
              child: Column(
                children: [
                  SetupMemoryStep(
                    color: c,
                    hasEmbeddingModel: _hasEmbeddingModel,
                  ),
                ],
              ),
            ),
            SetupStepId.voiceImage: () => SetupPage(
              title: L10n.t('setup_step_voice_image'),
              subtitle: L10n.t('setup_step_voice_image_desc'),
              color: c,
              child: SetupVoiceImageStep(color: c),
            ),
            SetupStepId.channels: () => SetupPage(
              title: L10n.t('setup_step_channels'),
              subtitle: L10n.t('setup_step_channels_desc'),
              color: c,
              child: SetupChannelsStep(color: c),
            ),
            SetupStepId.briefing: () => SetupPage(
              title: L10n.t('setup_step_briefing'),
              subtitle: L10n.t('setup_step_briefing_desc'),
              color: c,
              child: SetupBriefingStep(
                color: c,
                onChanged: (v) => setState(() => _briefingOn = v),
              ),
            ),
            SetupStepId.permissions: () => SetupPage(
              title: L10n.t('setup_step_permissions'),
              subtitle: L10n.t('setup_step_permissions_desc'),
              color: c,
              child: SetupPrivacyStep(
                color: c,
                notificationsGranted: notificationsSupported
                    ? _notifPermissionGranted
                    : null,
                notificationsAsking: _notifPermissionAsking,
                onAskNotifications: _askNotificationPermission,
              ),
            ),
            SetupStepId.summary: () => SetupPage(
              title: L10n.t('setup_step_check'),
              color: c,
              child: Column(
                crossAxisAlignment: CrossAxisAlignment.stretch,
                children: [
                  SetupSummaryStep(
                    color: c,
                    steps: pageSteps,
                    snapshot: snapshot,
                    visited: _visited,
                    labelOf: labelOf,
                    onGoTo: _goTo,
                  ),
                  const SizedBox(height: 12),
                  SetupCard(
                    color: c,
                    child: Column(
                      children: [
                        Row(
                          mainAxisAlignment: MainAxisAlignment.spaceBetween,
                          children: [
                            Text(
                              L10n.t('system_check'),
                              style: TextStyle(
                                fontSize: 13,
                                fontWeight: FontWeight.w500,
                                color: c.textSecondary,
                              ),
                            ),
                            Tooltip(
                              message: L10n.t('setup_check_refresh_tooltip'),
                              waitDuration: const Duration(milliseconds: 300),
                              child: InkWell(
                                onTap: _checking ? null : _checkDiagnostics,
                                child: Padding(
                                  padding: EdgeInsets.all(4),
                                  child: _checking
                                      ? SizedBox(
                                          width: 14,
                                          height: 14,
                                          child: CircularProgressIndicator(
                                            strokeWidth: 2,
                                            color: c.textDim,
                                          ),
                                        )
                                      : Icon(
                                          Icons.refresh,
                                          size: 16,
                                          color: c.textDim,
                                        ),
                                ),
                              ),
                            ),
                          ],
                        ),
                        SizedBox(height: 14),
                        SetupDiagRow(
                          title: L10n.t('backend_connection'),
                          ok: _backendOk,
                          color: c,
                          tooltip: L10n.t('setup_check_backend_tooltip'),
                        ),
                        SizedBox(height: 8),
                        SetupDiagRow(
                          title: L10n.t('local_models_status'),
                          ok: _modelsOk,
                          optional: _providerConfigured || _agentsOnly,
                          color: c,
                          tooltip: L10n.t('setup_check_models_tooltip'),
                        ),
                        SizedBox(height: 8),
                        SetupDiagRow(
                          title: L10n.t('setup_check_ready'),
                          ok: _providerConfigured
                              ? (_providerProblem ?? '').isEmpty
                              : _modelsOk,
                          optional: _agentsOnly,
                          color: c,
                        ),
                        if (_providerConfigured &&
                            (_providerProblem ?? '').isNotEmpty) ...[
                          SizedBox(height: 8),
                          Text(
                            L10n.t('setup_provider_fails', {
                              'name': _activeProviderName ?? '',
                              'e': _providerProblem!,
                            }),
                            style: TextStyle(
                              fontSize: 12,
                              height: 1.4,
                              color: MemoTheme.red,
                            ),
                          ),
                        ],
                        if (_chatDownload != null && !snapshot.hasModel) ...[
                          SizedBox(height: 14),
                          SetupDownloadProgressRow(
                            progress: _chatDownload!,
                            color: c,
                          ),
                          SizedBox(height: 6),
                          Text(
                            _chatDownload!.failed
                                ? _chatDownload!.error!
                                : L10n.t('setup_wait_for_download'),
                            key: const Key('setup_wait_for_download'),
                            style: TextStyle(
                              fontSize: 12,
                              height: 1.4,
                              color: _chatDownload!.failed
                                  ? MemoTheme.red
                                  : c.textDim,
                            ),
                          ),
                        ],
                        if (missing.any(
                          (s) => blocksNextStep(s, snapshot),
                        )) ...[
                          SizedBox(height: 12),
                          Container(
                            key: const Key('setup_missing_required'),
                            padding: EdgeInsets.all(10),
                            decoration: BoxDecoration(
                              color: MemoTheme.warningOrange.withValues(
                                alpha: 0.08,
                              ),
                              borderRadius: BorderRadius.circular(8),
                            ),
                            child: Text(
                              L10n.t('setup_missing_required', {
                                'steps': missing
                                    .where(
                                      (s) =>
                                          pageSteps.contains(s) &&
                                          blocksNextStep(s, snapshot),
                                    )
                                    .map(
                                      (s) => baseLabels[pageSteps.indexOf(s)],
                                    )
                                    .join(', '),
                              }),
                              style: TextStyle(
                                fontSize: 12,
                                color: MemoTheme.warningOrange,
                                height: 1.3,
                              ),
                            ),
                          ),
                        ],
                        if (!_backendOk ||
                            !(_modelsOk ||
                                _providerConfigured ||
                                _agentsOnly)) ...[
                          SizedBox(height: 12),
                          Container(
                            padding: EdgeInsets.all(10),
                            decoration: BoxDecoration(
                              color: MemoTheme.warningOrange.withValues(
                                alpha: 0.08,
                              ),
                              borderRadius: BorderRadius.circular(8),
                            ),
                            child: Text(
                              L10n.t('system_check_info'),
                              style: TextStyle(
                                fontSize: 11,
                                color: MemoTheme.warningOrange,
                                height: 1.3,
                              ),
                            ),
                          ),
                        ],
                      ],
                    ),
                  ),
                ],
              ),
            ),
          };
          final pages = [for (final id in pageSteps) builders[id]!];
          return ColoredBox(
            color: c.bgApp,
            child: SafeArea(
              child: Center(
                child: Padding(
                  padding: EdgeInsets.all(wide ? 24 : 8),
                  child: ConstrainedBox(
                    constraints: const BoxConstraints(
                      maxWidth: 1120,
                      maxHeight: 880,
                    ),
                    child: Material(
                      color: c.bgPanel,
                      shape: RoundedRectangleBorder(
                        borderRadius: BorderRadius.circular(24),
                        side: BorderSide(color: c.borderSoft),
                      ),
                      clipBehavior: Clip.antiAlias,
                      child: Row(
                        children: [
                          if (wide)
                            SizedBox(
                              width: 240,
                              child: Material(
                                color: c.bgElement,
                                child: Padding(
                                  padding: const EdgeInsets.all(24),
                                  child: Column(
                                    crossAxisAlignment:
                                        CrossAxisAlignment.start,
                                    children: [
                                      Icon(
                                        Icons.auto_awesome_rounded,
                                        color: MemoTheme.accent,
                                        size: 32,
                                      ),
                                      const SizedBox(height: 20),
                                      Text(
                                        L10n.t('setup_eyebrow'),
                                        style: TextStyle(
                                          color: c.textMain,
                                          fontSize: 24,
                                          fontWeight: FontWeight.w700,
                                        ),
                                      ),
                                      const SizedBox(height: 8),
                                      Text(
                                        L10n.t('setup_journey_desc'),
                                        style: TextStyle(
                                          color: c.textDim,
                                          fontSize: 13,
                                          height: 1.5,
                                        ),
                                      ),
                                      const SizedBox(height: 32),
                                      Expanded(
                                        child: SingleChildScrollView(
                                          child: Column(
                                            children: [
                                              for (
                                                var i = 0;
                                                i < labels.length;
                                                i++
                                              )
                                                stepTile(
                                                  i,
                                                  () => _goTo(pageSteps[i]),
                                                ),
                                            ],
                                          ),
                                        ),
                                      ),
                                      Text(
                                        L10n.t('setup_change_later'),
                                        style: TextStyle(
                                          fontSize: 12,
                                          height: 1.5,
                                          color: c.textDim,
                                        ),
                                      ),
                                    ],
                                  ),
                                ),
                              ),
                            ),
                          Expanded(
                            child: Column(
                              crossAxisAlignment: CrossAxisAlignment.stretch,
                              children: [
                                Padding(
                                  padding: EdgeInsets.fromLTRB(
                                    wide ? 32 : 20,
                                    24,
                                    wide ? 32 : 20,
                                    16,
                                  ),
                                  child: Column(
                                    crossAxisAlignment:
                                        CrossAxisAlignment.start,
                                    children: [
                                      Row(
                                        children: [
                                          Expanded(
                                            child: _buildPosition(
                                              c,
                                              page + 1,
                                              pages.length,
                                              onTap: wide || _saving
                                                  ? null
                                                  : () => _showSteps(
                                                      context,
                                                      pageSteps,
                                                      stepTile,
                                                    ),
                                            ),
                                          ),
                                          if (_isRerun)
                                            TextButton(
                                              key: const Key('setup_cancel'),
                                              onPressed: _saving
                                                  ? null
                                                  : _cancelRerun,
                                              child: Text(L10n.t('cancel')),
                                            ),
                                        ],
                                      ),
                                      const SizedBox(height: 12),
                                      ClipRRect(
                                        borderRadius: BorderRadius.circular(4),
                                        child: LinearProgressIndicator(
                                          value: (page + 1) / pages.length,
                                          minHeight: 3,
                                          color: MemoTheme.accent,
                                          backgroundColor: c.borderSoft,
                                        ),
                                      ),
                                    ],
                                  ),
                                ),
                                Expanded(
                                  child: SingleChildScrollView(
                                    controller: _pageScroll,
                                    padding: EdgeInsets.fromLTRB(
                                      wide ? 32 : 20,
                                      12,
                                      wide ? 32 : 20,
                                      24,
                                    ),
                                    child: KeyedSubtree(
                                      key: ValueKey(pageSteps[page]),
                                      child: pages[page](),
                                    ),
                                  ),
                                ),
                                Divider(height: 1, color: c.borderSoft),
                                Padding(
                                  padding: EdgeInsets.symmetric(
                                    horizontal: wide ? 32 : 20,
                                    vertical: 16,
                                  ),
                                  child: Column(
                                    children: [
                                      if (offerFinish) ...[
                                        _buildFinishNow(
                                          c,
                                          snapshot,
                                          narrow: narrow,
                                        ),
                                        const SizedBox(height: 12),
                                      ],
                                      Row(
                                        children: [
                                          if (page > 0)
                                            TextButton.icon(
                                              key: const Key('setup_back'),
                                              onPressed: _saving
                                                  ? null
                                                  : () => _goTo(
                                                      pageSteps[page - 1],
                                                    ),
                                              icon: const Icon(
                                                Icons.arrow_back,
                                                size: 16,
                                              ),
                                              label: Text(L10n.t('back')),
                                            ),
                                          const Spacer(),
                                          FilledButton.icon(
                                            key: const Key('setup_next'),
                                            onPressed: _saving || blocksNext
                                                ? null
                                                : lastPage
                                                ? (canFinish
                                                      ? () => _saveSetup()
                                                      : null)
                                                : () => _goTo(
                                                    pageSteps[page + 1],
                                                  ),
                                            icon: _saving
                                                ? const SizedBox(
                                                    width: 16,
                                                    height: 16,
                                                    child:
                                                        CircularProgressIndicator(
                                                          strokeWidth: 2,
                                                        ),
                                                  )
                                                : Icon(
                                                    lastPage
                                                        ? Icons.check
                                                        : Icons.arrow_forward,
                                                    size: 18,
                                                  ),
                                            label: Text(
                                              L10n.t(
                                                lastPage
                                                    ? 'start_button'
                                                    : 'next',
                                              ),
                                            ),
                                          ),
                                        ],
                                      ),
                                    ],
                                  ),
                                ),
                              ],
                            ),
                          ),
                        ],
                      ),
                    ),
                  ),
                ),
              ),
            ),
          );
        },
      ),
    );
  }

  /// "Step 2 / 12". With [onTap] it opens the list of steps.
  Widget _buildPosition(
    ThemeColors c,
    int current,
    int total, {
    VoidCallback? onTap,
  }) {
    final row = Row(
      mainAxisSize: MainAxisSize.min,
      children: [
        Icon(Icons.auto_awesome_outlined, color: MemoTheme.accent, size: 18),
        const SizedBox(width: 8),
        Flexible(
          child: Text(
            L10n.t('setup_progress', {
              'current': '$current',
              'total': '$total',
            }),
            style: TextStyle(fontSize: 12, color: c.textDim),
          ),
        ),
        if (onTap != null) Icon(Icons.expand_more, size: 18, color: c.textDim),
      ],
    );
    if (onTap == null) return row;
    return Align(
      alignment: Alignment.centerLeft,
      child: Tooltip(
        message: L10n.t('setup_all_steps'),
        child: InkWell(
          key: const Key('setup_step_list'),
          borderRadius: BorderRadius.circular(8),
          onTap: onTap,
          child: Padding(
            padding: const EdgeInsets.symmetric(vertical: 10),
            child: row,
          ),
        ),
      ),
    );
  }

  /// The way out before the last page, with what is left undone.
  Widget _buildFinishNow(
    ThemeColors c,
    SetupSnapshot snapshot, {
    required bool narrow,
  }) {
    // Memo then fetches its memory model by itself, see _saveSetup.
    final fetchesMemory =
        !_isRerun &&
        !_hasEmbeddingModel &&
        !_visited.contains(SetupStepId.embedding);
    final note = Text(
      L10n.t(
        fetchesMemory ? 'setup_finish_note_memory' : 'setup_finish_note',
        {'size': recommendedMemoryModel.sizeFormatted},
      ),
      style: TextStyle(fontSize: 12, height: 1.4, color: c.textDim),
    );
    final button = OutlinedButton(
      key: const Key('setup_finish_now'),
      onPressed: _saving ? null : () => _saveSetup(early: true),
      child: Text(
        L10n.t(
          _isRerun || snapshot.agentsOnly
              ? 'setup_finish'
              : 'setup_start_chatting',
        ),
      ),
    );
    if (narrow) {
      return Column(
        crossAxisAlignment: CrossAxisAlignment.stretch,
        children: [note, const SizedBox(height: 8), button],
      );
    }
    return Row(
      children: [Expanded(child: note), const SizedBox(width: 12), button],
    );
  }

  Widget _buildConnection(ThemeColors c) {
    final subscriptions = ref.watch(subscriptionsProvider).valueOrNull;
    final hardware = ref.watch(gpuInfoProvider);
    final gpu = hardware.valueOrNull ?? const GPUInfo();
    final connection = _connectionFor(gpu);
    final suits = _recommendedConnection(gpu);
    final freeName =
        ProviderDefaults.displayNames[setupFreeKeyProvider] ??
        setupFreeKeyProvider;
    final options = [
      (
        setupLocal,
        Icons.computer_outlined,
        // A phone and a browser are not the computer the model would run on.
        isMobilePlatform || kIsWeb
            ? 'setup_local_title_server'
            : 'setup_local_title',
        'setup_local_desc',
      ),
      (setupApi, Icons.key_outlined, 'setup_api_title', 'setup_api_desc'),
      (
        setupSubscriptions,
        Icons.account_circle_outlined,
        'setup_subs_title',
        'setup_subs_desc',
      ),
    ];
    return Column(
      crossAxisAlignment: CrossAxisAlignment.stretch,
      children: [
        LayoutBuilder(
          builder: (context, constraints) {
            final horizontal = constraints.maxWidth >= 620;
            final width = horizontal
                ? (constraints.maxWidth - 24) / 3
                : constraints.maxWidth;
            return Wrap(
              spacing: 12,
              runSpacing: 12,
              children: [
                for (final option in options)
                  SizedBox(
                    width: width,
                    child: SetupConnectionChoice(
                      key: ValueKey('setup_connection_${option.$1}'),
                      color: c,
                      selected: connection == option.$1,
                      recommended: suits == option.$1,
                      icon: option.$2,
                      title: L10n.t(option.$3),
                      description: L10n.t(option.$4),
                      onTap: () => _pickConnection(option.$1),
                    ),
                  ),
              ],
            );
          },
        ),
        const SizedBox(height: 8),
        Align(
          alignment: Alignment.centerLeft,
          child: TextButton.icon(
            key: const Key('setup_agents_only'),
            onPressed: () => _pickConnection(setupAgents),
            icon: Icon(
              connection == setupAgents
                  ? Icons.check_circle
                  : Icons.terminal_outlined,
              size: 18,
            ),
            label: Text(L10n.t('setup_agents_only')),
          ),
        ),
        const SizedBox(height: 12),
        if (connection == setupAgents)
          SetupCard(
            color: c,
            child: Text(
              L10n.t('setup_agents_desc'),
              key: const Key('setup_agents_desc'),
              style: TextStyle(color: c.textMain, fontSize: 13, height: 1.5),
            ),
          ),
        if (connection == setupLocal)
          SetupLocalModelCard(
            color: c,
            checking: _checking,
            chatModelCount: _localModelCount,
            onOpenStore: _openStore,
            download: _chatDownload,
            onCancelDownload: () {
              final d = _chatDownload;
              if (d != null) _cancelChatDownload(d);
            },
            onResumeDownload: () {
              final d = _chatDownload;
              if (d != null) _resumeChatDownload(d);
            },
            recommended: hardware.isLoading ? null : recommendedChatModel(gpu),
            gpu: gpu,
            startingDownload: _startingChatDownload,
            startError: _chatDownloadError,
            onDownloadRecommended: () =>
                _downloadChatModel(recommendedChatModel(gpu)),
          ),
        if (connection == setupApi)
          SetupCard(
            color: c,
            child: Column(
              crossAxisAlignment: CrossAxisAlignment.start,
              children: [
                if (_providerConfigured) ...[
                  _buildProviderState(c),
                  const SizedBox(height: 12),
                ] else ...[
                  Text(
                    L10n.t('setup_api_free_how', {'name': freeName}),
                    style: TextStyle(
                      color: c.textMain,
                      fontSize: 13,
                      height: 1.5,
                    ),
                  ),
                  const SizedBox(height: 12),
                ],
                Wrap(
                  spacing: 10,
                  runSpacing: 10,
                  children: [
                    if (!_providerConfigured)
                      FilledButton.icon(
                        key: const Key('setup_api_free'),
                        onPressed: () => _addProvider(setupFreeKeyProvider),
                        icon: const Icon(Icons.key_outlined, size: 18),
                        label: Text(
                          L10n.t('setup_api_free_button', {'name': freeName}),
                        ),
                      ),
                    OutlinedButton.icon(
                      key: const Key('setup_api_other'),
                      onPressed: () => _addProvider(null),
                      icon: const Icon(Icons.add_link, size: 18),
                      label: Text(L10n.t('setup_provider_connect_button')),
                    ),
                  ],
                ),
              ],
            ),
          ),
        if (connection == setupSubscriptions) ...[
          ClipRRect(
            borderRadius: BorderRadius.circular(14),
            child: const SubscriptionsTab(embedded: true),
          ),
          const SizedBox(height: 12),
          Text(
            L10n.t('setup_subs_wait'),
            style: TextStyle(color: c.textDim, fontSize: 12, height: 1.5),
          ),
          const SizedBox(height: 12),
          Align(
            alignment: Alignment.centerRight,
            child: FilledButton.icon(
              key: const Key('setup_use_subscription'),
              onPressed:
                  _connectingSubscription ||
                      subscriptions == null ||
                      subscriptions.accounts.isEmpty ||
                      subscriptions.models.isEmpty
                  ? null
                  : _useSubscription,
              icon: const Icon(Icons.check, size: 18),
              label: Text(L10n.t('setup_subs_use')),
            ),
          ),
        ],
        if (connection == setupSubscriptions &&
            _activeProviderName == 'Subscriptions')
          Padding(
            padding: const EdgeInsets.only(top: 12),
            child: Text(
              L10n.t('setup_subs_ready'),
              style: TextStyle(color: MemoTheme.green, fontSize: 13),
            ),
          ),
        if (connection == setupSubscriptions && _subscriptionError != null)
          Padding(
            padding: const EdgeInsets.only(top: 12),
            child: Text(
              _subscriptionError!,
              style: TextStyle(color: MemoTheme.red, fontSize: 13),
            ),
          ),
      ],
    );
  }

  /// Adds a provider, [type] preselected, and tries it at once.
  Future<void> _addProvider(String? type) async {
    _pickConnection(setupApi);
    final before = _activeProviderName;
    await _connectProvider(type: type);
    if (mounted && _activeProviderName != before) await _checkProvider();
  }

  /// Tries the provider in use with one short message. Saving a key proves nothing:
  /// a mistyped one or an account without credit would only show up at the first
  /// real message, ten pages later.
  Future<void> _checkProvider() async {
    final name = _activeProviderName;
    if (name == null || _checkingProvider) return;
    setState(() {
      _checkingProvider = true;
      _providerProblem = null;
    });
    String? problem;
    try {
      final config = (await ref.read(providerListProvider.future))
          .where((p) => p.name == name)
          .firstOrNull;
      // A CLI agent has no key to check; nothing is claimed about it.
      if (config != null && !ProviderDefaults.isCLIType(config.type)) {
        final result = await ref.read(apiClientProvider).testProvider(config);
        final error = result['error'];
        problem = result['connected'] == true
            ? ''
            : error is String && error.isNotEmpty
            ? FriendlyError.describeGeneric(error)
            : L10n.t('setup_provider_no_answer');
      }
    } catch (e) {
      problem = FriendlyError.describeGeneric(e);
    }
    if (!mounted) return;
    setState(() {
      _checkingProvider = false;
      if (name == _activeProviderName) _providerProblem = problem;
    });
  }

  /// Corrects the key or model of the provider in use, instead of adding it a
  /// second time.
  Future<void> _editProvider() async {
    ProviderConfig? config;
    try {
      config = (await ref.read(providerListProvider.future))
          .where((p) => p.name == _activeProviderName)
          .firstOrNull;
    } catch (e) {
      debugPrint('setup: could not read the saved provider: $e');
    }
    if (config == null || !mounted) return;
    final saved = await showDialog<Object>(
      context: context,
      builder: (_) => ProviderConfigDialog(existing: config),
    );
    if (saved == null || !mounted) return;
    ref.invalidate(providerListProvider);
    await _checkDiagnostics(); // it may have a new name now
    if (mounted) await _checkProvider();
  }

  Widget _buildProviderState(ThemeColors c) {
    final name = {'name': _activeProviderName ?? ''};
    final problem = _providerProblem;
    final works = !_checkingProvider && problem == '';
    final fails = !_checkingProvider && (problem ?? '').isNotEmpty;
    return Column(
      crossAxisAlignment: CrossAxisAlignment.start,
      children: [
        Row(
          crossAxisAlignment: CrossAxisAlignment.start,
          children: [
            if (_checkingProvider)
              const SizedBox(
                width: 16,
                height: 16,
                child: CircularProgressIndicator(strokeWidth: 2),
              )
            else
              Icon(
                works
                    ? Icons.check_circle_outline
                    : fails
                    ? Icons.error_outline
                    : Icons.info_outline,
                size: 18,
                color: works
                    ? MemoTheme.green
                    : fails
                    ? MemoTheme.red
                    : c.textDim,
              ),
            const SizedBox(width: 8),
            Expanded(
              child: Text(
                _checkingProvider
                    ? L10n.t('setup_provider_checking', name)
                    : works
                    ? L10n.t('setup_provider_connected', name)
                    : fails
                    ? L10n.t('setup_provider_fails', {...name, 'e': problem!})
                    : L10n.t('setup_provider_unverified', name),
                key: const Key('setup_provider_state'),
                style: TextStyle(
                  color: works
                      ? MemoTheme.green
                      : fails
                      ? MemoTheme.red
                      : c.textMain,
                  fontSize: 13,
                  height: 1.4,
                ),
              ),
            ),
          ],
        ),
        if (!_checkingProvider && !works)
          Wrap(
            spacing: 8,
            children: [
              TextButton(
                key: const Key('setup_provider_check'),
                onPressed: _checkProvider,
                child: Text(L10n.t('setup_provider_check')),
              ),
              if (fails)
                TextButton(
                  key: const Key('setup_provider_edit'),
                  onPressed: _editProvider,
                  child: Text(L10n.t('setup_provider_edit')),
                ),
            ],
          ),
      ],
    );
  }

  Future<void> _useSubscription() async {
    if (_connectingSubscription) return;
    setState(() {
      _connectingSubscription = true;
      _subscriptionError = null;
    });
    try {
      await ref.read(apiClientProvider).setActiveProvider('Subscriptions');
      if (!mounted) return;
      ref.read(activeProviderTypeProvider.notifier).setActive('Subscriptions');
      ref.invalidate(providerListProvider);
      await _checkDiagnostics();
    } catch (e) {
      if (mounted) {
        setState(() => _subscriptionError = FriendlyError.describeGeneric(e));
      }
    } finally {
      if (mounted) setState(() => _connectingSubscription = false);
    }
  }
}

// ─── Helpers ─────────────────────────────────────────────────────
