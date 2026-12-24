import 'dart:async';

import 'package:flutter/material.dart';
import 'package:flutter/foundation.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:shared_preferences/shared_preferences.dart';
import 'package:memo_flutter/core/api_client.dart';
import 'package:memo_flutter/core/l10n.dart';
import 'package:memo_flutter/core/local_session_state.dart';
import 'package:memo_flutter/core/system_install.dart';
import 'package:memo_flutter/models/local_model.dart';
import 'package:memo_flutter/models/mail.dart';
import 'package:memo_flutter/models/twin.dart';
import 'package:memo_flutter/providers/mail_provider.dart';
import 'package:memo_flutter/models/gpu_info.dart';
import 'package:memo_flutter/models/provider_config.dart';
import 'package:memo_flutter/models/provider_models.dart';
import 'package:memo_flutter/models/subscriptions.dart';
import 'package:memo_flutter/providers/auth_gate_provider.dart';
import 'package:memo_flutter/providers/chat_provider.dart';
import 'package:memo_flutter/providers/models_provider.dart';
import 'package:memo_flutter/providers/provider_provider.dart';
import 'package:memo_flutter/providers/settings_provider.dart';
import 'package:memo_flutter/widgets/provider_config_dialog.dart';
import 'package:memo_flutter/widgets/setup/setup_progress.dart';
import 'package:memo_flutter/widgets/setup_wizard_view.dart';

class _Api extends MemoApiClient {
  _Api({this.localModels = const []}) : super(baseUrl: 'http://memo.test');
  List<LocalModel> localModels;
  String active = '', prompt = '';
  Map<String, dynamic> replyModel = {};
  bool completed = false, loginStarted = false, memoryDeclined = false;
  @override
  Future<void> stopEmbeddingModel() async => memoryDeclined = true;

  /// Every provider switch, '' being the local model (which the backend starts).
  final activated = <String>[];
  @override
  Future<bool> isAlive() async => true;
  @override
  Future<TwinState> getTwinState() async =>
      TwinState(const [], const {}, const [], const [], replyModel);
  @override
  Future<List<LocalModel>> listLocalModels() async => localModels;

  /// What trying a provider answers.
  Map<String, dynamic> testResult = {'connected': true, 'error': ''};
  @override
  Future<Map<String, dynamic>> testProvider(ProviderConfig config) async =>
      testResult;

  /// What was downloaded, and where it comes from.
  final downloaded = <String>[];
  @override
  Future<List<GGUFFile>> getModelFiles(String repoId) async => const [
    GGUFFile(filename: 'model-Q4_K_M.gguf', size: 100),
  ];
  @override
  Future<void> downloadModel(
    String repoId,
    String filename, {
    int expectedSize = 0,
  }) async => downloaded.add('$repoId/$filename');
  @override
  Future<List<String>> getEffortLevels(String type, {String? model}) async =>
      const [];

  final cancelledDownloads = <String>[];
  @override
  Future<void> cancelDownload(String repoId, String filename) async =>
      cancelledDownloads.add('$repoId/$filename');
  @override
  Future<String> getActiveProvider() async => active;
  @override
  Future<void> setActiveProvider(String name) async {
    activated.add(name);
    active = name;
  }

  /// What the backend was told to write in.
  String uiLanguage = '';
  @override
  Future<void> setUILanguage(String lang) async => uiLanguage = lang;

  @override
  Future<bool> getOnboardingComplete() async => completed;
  @override
  Future<void> setOnboardingComplete(bool value) async {
    completed = value;
  }

  @override
  Future<String> getSystemPrompt() async => prompt;
  @override
  Future<void> setSystemPrompt(String value) async {
    prompt = value;
  }

  @override
  Future<String> startSubscriptionLogin(String vendor) async {
    loginStarted = true;
    return 'https://example.com/login';
  }
}

class _Mail extends MailAccountsNotifier {
  _Mail(this.accounts);
  final List<MailAccount> accounts;
  @override
  Future<List<MailAccount>> build() async => accounts;
}

class _Providers extends ProviderListNotifier {
  _Providers([this.saved = const []]);
  final List<ProviderConfig> saved;
  @override
  Future<List<ProviderConfig>> build() async => saved;
}

class _Active extends ActiveProviderNotifier {
  @override
  Future<String> build() async => '';
}

class _Subs extends SubscriptionsNotifier {
  _Subs(this.api);
  final _Api api;
  @override
  Future<SubscriptionsState> build() async => const SubscriptionsState(
    bundled: true,
    running: true,
    providers: ['codex'],
  );
  @override
  Future<void> reload() async {
    if (api.loginStarted)
      state = const AsyncData(
        SubscriptionsState(
          bundled: true,
          running: true,
          providers: ['codex'],
          accounts: [
            SubscriptionAccount(provider: 'codex', email: 'test@example.com'),
          ],
          models: [ProviderModel(id: 'chat-model', ownedBy: 'codex')],
          model: 'chat-model',
          login: SubscriptionLogin(provider: 'codex', done: true),
        ),
      );
  }
}

void main() {
  testWidgets(
    'an embedding model alone is not a ready local chat model',
    (tester) async {
      SharedPreferences.setMockInitialValues({});
      final prefs = await SharedPreferences.getInstance();
      final api = _Api(
        localModels: [
          const LocalModel(
            repoId: 'embedding',
            filename: 'embedding.gguf',
            size: 1,
            path: '/test/embedding.gguf',
            isEmbedding: true,
          ),
        ],
      );
      await tester.pumpWidget(
        ProviderScope(
          overrides: [
            prefsProvider.overrideWithValue(prefs),
            apiClientProvider.overrideWithValue(api),
            subscriptionsProvider.overrideWith(() => _Subs(api)),
            gpuInfoProvider.overrideWith((ref) async => const GPUInfo()),
            downloadProgressProvider.overrideWith(
              (ref) => Stream.value(<DownloadProgress>[]),
            ),
          ],
          child: const MaterialApp(home: Scaffold(body: SetupWizardOverlay())),
        ),
      );
      await tester.pumpAndSettle();
      // Language, then the model page.
      await tester.tap(find.byKey(const Key('setup_next')));
      await tester.pumpAndSettle();
      // Local is the default choice: it proposes a chat model, the embedding
      // model does not count as one.
      expect(
        find.byKey(const Key('setup_download_recommended')),
        findsOneWidget,
      );
      expect(find.byKey(const Key('setup_local_ready')), findsNothing);
      expect(find.byKey(const Key('setup_open_store')), findsOneWidget);
      // Without a chat model the required step blocks "next".
      expect(
        tester
            .widget<FilledButton>(find.byKey(const Key('setup_next')))
            .onPressed,
        isNull,
      );
      expect(tester.takeException(), isNull);
      await tester.pumpWidget(const SizedBox.shrink());
    },
    variant: TargetPlatformVariant({TargetPlatform.linux}),
  );

  // The phone connects (MobileConnectScreen) and signs in (AuthGateOverlay)
  // before the wizard can matter, and the wizard is only for a server that
  // was never set up. These pin the three states a phone can be in.
  Future<void> pumpMobileWizard(
    WidgetTester tester, {
    required _Api api,
    String savedUrl = 'http://memo.test:8090',
    AuthGateState gate = AuthGateState.ok,
  }) async {
    SharedPreferences.setMockInitialValues({
      if (savedUrl.isNotEmpty) 'memo_api_base_url': savedUrl,
    });
    final prefs = await SharedPreferences.getInstance();
    await tester.pumpWidget(
      ProviderScope(
        overrides: [
          prefsProvider.overrideWithValue(prefs),
          apiClientProvider.overrideWithValue(api),
          authGateProvider.overrideWith(
            (ref) => Stream.value(AuthGateInfo(gate)),
          ),
          gpuInfoProvider.overrideWith((ref) async => const GPUInfo()),
          downloadProgressProvider.overrideWith(
            (ref) => Stream.value(<DownloadProgress>[]),
          ),
        ],
        child: const MaterialApp(home: Scaffold(body: SetupWizardOverlay())),
      ),
    );
    await tester.pumpAndSettle();
  }

  testWidgets(
    'phone: a server that is already set up never shows the wizard',
    (tester) async {
      await pumpMobileWizard(tester, api: _Api()..completed = true);
      expect(find.byKey(const Key('setup_next')), findsNothing);
      await tester.pumpWidget(const SizedBox.shrink());
    },
    variant: TargetPlatformVariant({TargetPlatform.android}),
  );

  // A system can have set its Memo up before the window opened for the first time.
  testWidgets('a Memo of the system shows the wizard only when it is not set up', (
    tester,
  ) async {
    debugPartOfSystem = true;
    addTearDown(() => debugPartOfSystem = null);
    final done = _Api()..completed = true;
    SharedPreferences.setMockInitialValues({});
    final prefs = await SharedPreferences.getInstance();
    await tester.pumpWidget(
      ProviderScope(
        overrides: [
          prefsProvider.overrideWithValue(prefs),
          apiClientProvider.overrideWithValue(done),
          authGateProvider.overrideWith(
            (ref) => Stream.value(const AuthGateInfo(AuthGateState.ok)),
          ),
        ],
        child: const MaterialApp(home: Scaffold(body: SetupWizardOverlay())),
      ),
    );
    for (var frame = 0; frame < 5; frame++) {
      expect(find.byKey(const Key('setup_next')), findsNothing, reason: 'frame $frame');
      await tester.pump(const Duration(milliseconds: 20));
    }
    await tester.pumpWidget(const SizedBox.shrink());

    await pumpMobileWizard(tester, api: _Api());
    expect(find.byKey(const Key('setup_next')), findsOneWidget);
    // The installer asked for the language and the look.
    expect(find.text(L10n.t('setup_step_language_theme')), findsNothing);
    await tester.pumpWidget(const SizedBox.shrink());
  });

  testWidgets(
    'phone: the wizard waits for a saved server address and for sign-in',
    (tester) async {
      await pumpMobileWizard(tester, api: _Api(), savedUrl: '');
      expect(
        find.byKey(const Key('setup_next')),
        findsNothing,
        reason: 'no address yet: the connect screen owns the phone',
      );
      await pumpMobileWizard(
        tester,
        api: _Api(),
        gate: AuthGateState.loginNeeded,
      );
      expect(
        find.byKey(const Key('setup_next')),
        findsNothing,
        reason: 'signed out: the login gate owns the phone',
      );
      await tester.pumpWidget(const SizedBox.shrink());
    },
    variant: TargetPlatformVariant({TargetPlatform.android}),
  );

  testWidgets(
    'phone: a never-set-up server starts the wizard at language and theme, with no server step',
    (tester) async {
      await pumpMobileWizard(tester, api: _Api());
      expect(find.text(L10n.t('setup_step_language_theme')), findsWidgets);
      // The old first page asked for an address and a token in two fields.
      expect(find.byType(TextField), findsNothing);
      await tester.tap(find.byKey(const Key('setup_next')));
      await tester.pumpAndSettle();
      await tester.tap(find.byKey(const Key('setup_back')));
      await tester.pumpAndSettle();
      expect(find.text(L10n.t('setup_step_language_theme')), findsWidgets);
      expect(tester.takeException(), isNull);
      await tester.pumpWidget(const SizedBox.shrink());
    },
    variant: TargetPlatformVariant({TargetPlatform.android}),
  );

  Future<void> pumpDesktopWizard(
    WidgetTester tester,
    _Api api, {
    List<MailAccount> mail = const [],
    List<ProviderConfig> providers = const [],
    Stream<List<DownloadProgress>>? downloads,
    Map<String, Object> saved = const {},
    Size size = const Size(1100, 900),
    GPUInfo gpu = const GPUInfo(),
  }) async {
    tester.view.physicalSize = size;
    tester.view.devicePixelRatio = 1;
    addTearDown(tester.view.reset);
    SharedPreferences.setMockInitialValues(saved);
    final prefs = await SharedPreferences.getInstance();
    await tester.pumpWidget(
      ProviderScope(
        overrides: [
          prefsProvider.overrideWithValue(prefs),
          apiClientProvider.overrideWithValue(api),
          providerListProvider.overrideWith(() => _Providers(providers)),
          activeProviderTypeProvider.overrideWith(_Active.new),
          mailAccountsProvider.overrideWith(() => _Mail(mail)),
          subscriptionsProvider.overrideWith(() => _Subs(api)),
          gpuInfoProvider.overrideWith((ref) async => gpu),
          downloadProgressProvider.overrideWith(
            (ref) => downloads ?? Stream.value(<DownloadProgress>[]),
          ),
        ],
        child: const MaterialApp(home: Scaffold(body: SetupWizardOverlay())),
      ),
    );
    await tester.pumpAndSettle();
  }

  Future<void> tapStep(WidgetTester tester, String label) async {
    // The side list tile; the summary rows repeat the same label.
    final tile = find.widgetWithText(ListTile, label);
    final f = tile.evaluate().isNotEmpty ? tile : find.text(label);
    await tester.ensureVisible(f);
    await tester.pumpAndSettle();
    await tester.tap(f);
    await tester.pumpAndSettle();
  }

  FilledButton nextButton(WidgetTester tester) =>
      tester.widget<FilledButton>(find.byKey(const Key('setup_next')));

  testWidgets(
    'the model step is required: starred, and nothing moves on or finishes without a model',
    (tester) async {
      await pumpDesktopWizard(tester, _Api());
      expect(find.text('${L10n.t('setup_step_model')} *'), findsOneWidget);
      // Language, then persona: free to move on.
      expect(nextButton(tester).onPressed, isNotNull);
      await tester.tap(find.byKey(const Key('setup_next')));
      await tester.pumpAndSettle();
      await tester.tap(find.byKey(const Key('setup_next')));
      await tester.pumpAndSettle();
      // The model page: required and empty, so "next" is off.
      expect(nextButton(tester).onPressed, isNull);
      // Jumping ahead through the side list still cannot finish.
      await tapStep(tester, L10n.t('setup_step_check'));
      expect(find.byKey(const Key('setup_missing_required')), findsOneWidget);
      expect(nextButton(tester).onPressed, isNull);
      expect(tester.takeException(), isNull);
      await tester.pumpWidget(const SizedBox.shrink());
    },
    variant: TargetPlatformVariant({TargetPlatform.linux}),
  );

  final chatModel = [
    const LocalModel(
      repoId: 'chat',
      filename: 'chat.gguf',
      size: 1,
      path: '/test/chat.gguf',
      isEmbedding: false,
    ),
  ];
  const account = MailAccount(id: 'g1', email: 'me@example.com');
  const writer = ProviderConfig(type: 'groq', name: 'Groq', model: 'm', enabled: true);

  testWidgets(
    'no mail account: the reply-model step is not in the list at all',
    (tester) async {
      await pumpDesktopWizard(tester, _Api(localModels: chatModel));
      expect(find.text(L10n.t('setup_step_mail_model')), findsNothing);
      expect(find.text(L10n.t('setup_step_mail')), findsOneWidget);
      await tester.pumpWidget(const SizedBox.shrink());
    },
    variant: TargetPlatformVariant({TargetPlatform.linux}),
  );

  testWidgets(
    'mail with a local model only: nothing can write replies, so nothing is demanded',
    (tester) async {
      await pumpDesktopWizard(
        tester,
        _Api(localModels: chatModel),
        mail: const [account],
        // A coding agent answers chats, but writes no mail either.
        providers: const [
          ProviderConfig(type: 'codex-cli', name: 'Codex', model: 'm', enabled: true),
        ],
      );
      await tapStep(tester, L10n.t('setup_step_mail_model'));
      expect(
        find.byKey(const Key('setup_mail_model_unavailable')),
        findsOneWidget,
      );
      expect(nextButton(tester).onPressed, isNotNull);
      await tapStep(tester, L10n.t('setup_step_check'));
      expect(find.byKey(const Key('setup_missing_required')), findsNothing);
      expect(nextButton(tester).onPressed, isNotNull);
      expect(tester.takeException(), isNull);
      await tester.pumpWidget(const SizedBox.shrink());
    },
    variant: TargetPlatformVariant({TargetPlatform.linux}),
  );

  testWidgets(
    'a connected mail account makes the reply model required and blocks finishing',
    (tester) async {
      await pumpDesktopWizard(
        tester,
        _Api(localModels: chatModel),
        mail: const [account],
        providers: const [writer],
      );
      expect(find.text('${L10n.t('setup_step_mail_model')} *'), findsOneWidget);
      // Jump to the reply-model page through the side list.
      await tapStep(tester, '${L10n.t('setup_step_mail_model')} *');
      expect(
        find.byKey(const Key('setup_mail_model_required')),
        findsOneWidget,
      );
      expect(nextButton(tester).onPressed, isNull);
      // The summary names the missing step and cannot finish.
      await tapStep(tester, L10n.t('setup_step_check'));
      expect(find.byKey(const Key('setup_missing_required')), findsOneWidget);
      expect(
        find.textContaining(L10n.t('setup_step_mail_model')),
        findsWidgets,
      );
      expect(nextButton(tester).onPressed, isNull);
      expect(tester.takeException(), isNull);
      await tester.pumpWidget(const SizedBox.shrink());
    },
    variant: TargetPlatformVariant({TargetPlatform.linux}),
  );

  testWidgets(
    'with a mail account and a saved reply model the wizard can finish',
    (tester) async {
      final api = _Api(localModels: chatModel)
        ..replyModel = {'provider': 'Subscriptions', 'model': 'm1'};
      await pumpDesktopWizard(
        tester,
        api,
        mail: const [account],
        providers: const [writer],
      );
      await tapStep(tester, '${L10n.t('setup_step_mail_model')} *');
      expect(find.byKey(const Key('setup_mail_model_ready')), findsOneWidget);
      expect(nextButton(tester).onPressed, isNotNull);
      await tapStep(tester, L10n.t('setup_step_check'));
      expect(find.byKey(const Key('setup_missing_required')), findsNothing);
      expect(nextButton(tester).onPressed, isNotNull);
      expect(tester.takeException(), isNull);
      await tester.pumpWidget(const SizedBox.shrink());
    },
    variant: TargetPlatformVariant({TargetPlatform.linux}),
  );

  testWidgets(
    'finishing a re-run does not overwrite the persona the user already has',
    (tester) async {
      tester.view.physicalSize = const Size(1100, 900);
      tester.view.devicePixelRatio = 1;
      addTearDown(tester.view.reset);
      SharedPreferences.setMockInitialValues({'memo_setup_rerun': true});
      final prefs = await SharedPreferences.getInstance();
      final api = _Api(localModels: chatModel)..prompt = 'my own prompt';
      await tester.pumpWidget(
        ProviderScope(
          overrides: [
            prefsProvider.overrideWithValue(prefs),
            apiClientProvider.overrideWithValue(api),
            providerListProvider.overrideWith(_Providers.new),
            activeProviderTypeProvider.overrideWith(_Active.new),
            mailAccountsProvider.overrideWith(() => _Mail(const [])),
            subscriptionsProvider.overrideWith(() => _Subs(api)),
            gpuInfoProvider.overrideWith((ref) async => const GPUInfo()),
            downloadProgressProvider.overrideWith(
              (ref) => Stream.value(<DownloadProgress>[]),
            ),
          ],
          child: const MaterialApp(home: Scaffold(body: SetupWizardOverlay())),
        ),
      );
      await tester.pumpAndSettle();
      await tapStep(tester, L10n.t('setup_step_check'));
      await tester.tap(find.byKey(const Key('setup_next')));
      await tester.pumpAndSettle();
      expect(api.completed, true);
      // A downloaded model and no provider: "ready to chat" starts the model.
      expect(api.activated, ['']);
      expect(api.prompt, 'my own prompt');
      expect(prefs.getBool('memo_setup_rerun') ?? false, false);
      await tester.pumpWidget(const SizedBox.shrink());
    },
    variant: TargetPlatformVariant({TargetPlatform.linux}),
  );

  testWidgets(
    'the summary lists every step with its state and a row goes back to it',
    (tester) async {
      await pumpDesktopWizard(tester, _Api(localModels: chatModel));
      await tapStep(tester, L10n.t('setup_step_check'));
      // Required and done: the model; never opened: embedding.
      expect(find.byKey(const Key('setup_summary_model')), findsOneWidget);
      expect(
        find.descendant(
          of: find.byKey(const Key('setup_summary_model')),
          matching: find.text(L10n.t('setup_summary_done')),
        ),
        findsOneWidget,
      );
      expect(
        find.descendant(
          of: find.byKey(const Key('setup_summary_embedding')),
          matching: find.text(L10n.t('setup_summary_skipped')),
        ),
        findsOneWidget,
      );
      expect(find.text(L10n.t('setup_summary_no_memory')), findsOneWidget);
      // Opening a page is not doing it: known results stay "skipped", the rest
      // was only looked at.
      await tapStep(tester, L10n.t('setup_step_embedding'));
      await tapStep(tester, L10n.t('setup_step_decision'));
      await tapStep(tester, L10n.t('setup_step_check'));
      expect(
        find.descendant(
          of: find.byKey(const Key('setup_summary_decision')),
          matching: find.text(L10n.t('setup_summary_reviewed')),
        ),
        findsOneWidget,
      );
      expect(
        find.descendant(
          of: find.byKey(const Key('setup_summary_embedding')),
          matching: find.text(L10n.t('setup_summary_skipped')),
        ),
        findsOneWidget,
      );
      // Tapping a row opens that step.
      await tester.ensureVisible(
        find.byKey(const Key('setup_summary_embedding')),
      );
      await tester.tap(find.byKey(const Key('setup_summary_embedding')));
      await tester.pumpAndSettle();
      expect(
        find.byKey(const Key('setup_embedding_skip_note')),
        findsOneWidget,
      );
      expect(tester.takeException(), isNull);
      await tester.pumpWidget(const SizedBox.shrink());
    },
    variant: TargetPlatformVariant({TargetPlatform.linux}),
  );

  testWidgets(
    'decision model, memory and voice/image have their own optional pages',
    (tester) async {
      await pumpDesktopWizard(tester, _Api(localModels: chatModel));
      for (final step in [
        ('setup_step_decision', 'decision_tab_title'),
        ('setup_step_preferences', 'setup_memory_enabled_title'),
        ('setup_step_voice_image', 'stt_providers_title'),
        ('setup_step_voice_image', 'image_section_title'),
        ('setup_step_channels', 'setup_channels_tip'),
        ('setup_step_briefing', 'setup_briefing_morning_title'),
        ('setup_step_permissions', 'setup_backup_title'),
      ]) {
        // Optional: no star on the label, and "next" stays available.
        expect(find.text('${L10n.t(step.$1)} *'), findsNothing);
        await tapStep(tester, L10n.t(step.$1));
        expect(find.text(L10n.t(step.$2)), findsWidgets, reason: step.$1);
        expect(nextButton(tester).onPressed, isNotNull, reason: step.$1);
      }
      expect(tester.takeException(), isNull);
      await tester.pumpWidget(const SizedBox.shrink());
    },
    variant: TargetPlatformVariant({TargetPlatform.linux}),
  );

  testWidgets(
    'whoever wants to choose opens the Model Store window',
    (tester) async {
      await pumpDesktopWizard(tester, _Api());
      await tester.tap(find.byKey(const Key('setup_next')));
      await tester.pumpAndSettle();
      await tester.ensureVisible(find.byKey(const Key('setup_open_store')));
      await tester.pumpAndSettle();
      await tester.tap(find.byKey(const Key('setup_open_store')));
      await tester.pump(const Duration(milliseconds: 300));
      expect(find.byKey(const Key('setup_model_store_dialog')), findsOneWidget);
      await tester.tap(find.byKey(const Key('setup_store_done')));
      await tester.pumpAndSettle();
      expect(find.byKey(const Key('setup_model_store_dialog')), findsNothing);
      await tester.pumpWidget(const SizedBox.shrink());
    },
    variant: TargetPlatformVariant({TargetPlatform.linux}),
  );

  testWidgets(
    'one tap downloads the model that suits this computer',
    (tester) async {
      final api = _Api();
      await pumpDesktopWizard(
        tester,
        api,
        gpu: const GPUInfo(ramTotalMb: 16384),
      );
      await tester.tap(find.byKey(const Key('setup_next')));
      await tester.pumpAndSettle();
      expect(
        find.descendant(
          of: find.byKey(const ValueKey('setup_connection_local')),
          matching: find.text(L10n.t('setup_recommended')),
        ),
        findsOneWidget,
      );
      expect(find.text('Qwen 3 4B'), findsOneWidget);
      expect(find.byKey(const Key('setup_local_weak')), findsNothing);
      final button = find.byKey(const Key('setup_download_recommended'));
      await tester.ensureVisible(button);
      await tester.pumpAndSettle();
      await tester.tap(button);
      await tester.pumpAndSettle();
      expect(api.downloaded, ['Qwen/Qwen3-4B-GGUF/model-Q4_K_M.gguf']);
      expect(tester.takeException(), isNull);
      await tester.pumpWidget(const SizedBox.shrink());
    },
    variant: TargetPlatformVariant({TargetPlatform.linux}),
  );

  testWidgets(
    'a small computer is pointed to a free key, with a vendor that gives one',
    (tester) async {
      await pumpDesktopWizard(
        tester,
        _Api(),
        gpu: const GPUInfo(ramTotalMb: 4096),
      );
      await tester.tap(find.byKey(const Key('setup_next')));
      await tester.pumpAndSettle();
      expect(
        find.descendant(
          of: find.byKey(const ValueKey('setup_connection_api')),
          matching: find.text(L10n.t('setup_recommended')),
        ),
        findsOneWidget,
      );
      final free = find.byKey(const Key('setup_api_free'));
      await tester.ensureVisible(free);
      await tester.pumpAndSettle();
      await tester.tap(free);
      await tester.pump();
      await tester.pump(const Duration(milliseconds: 300));
      expect(
        tester
            .widget<ProviderConfigDialog>(find.byType(ProviderConfigDialog))
            .initialType,
        setupFreeKeyProvider,
      );
      expect(ProviderDefaults.hasGenuineFreeTier(setupFreeKeyProvider), isTrue);
      await tester.pumpWidget(const SizedBox.shrink());
    },
    variant: TargetPlatformVariant({TargetPlatform.linux}),
  );

  testWidgets(
    'somebody who only wants Memo for a coding agent needs no model',
    (tester) async {
      final api = _Api();
      await pumpDesktopWizard(tester, api);
      await tester.tap(find.byKey(const Key('setup_next')));
      await tester.pumpAndSettle();
      expect(nextButton(tester).onPressed, isNull);
      expect(find.byKey(const Key('setup_finish_now')), findsNothing);
      final agents = find.byKey(const Key('setup_agents_only'));
      await tester.ensureVisible(agents);
      await tester.pumpAndSettle();
      await tester.tap(agents);
      await tester.pumpAndSettle();
      expect(find.byKey(const Key('setup_agents_desc')), findsOneWidget);
      expect(nextButton(tester).onPressed, isNotNull);

      await tapStep(tester, L10n.t('setup_step_check'));
      expect(find.byKey(const Key('setup_missing_required')), findsNothing);
      expect(find.text(L10n.t('setup_summary_no_model')), findsOneWidget);
      final container = ProviderScope.containerOf(
        tester.element(find.byType(SetupWizardOverlay)),
      );
      await tester.tap(find.byKey(const Key('setup_next')));
      await tester.pumpAndSettle();
      expect(api.completed, true);
      expect(api.activated, isEmpty);
      expect(container.read(afterSetupProvider), AfterSetup.agents);
      expect(tester.takeException(), isNull);
      await tester.pumpWidget(const SizedBox.shrink());
    },
    variant: TargetPlatformVariant({TargetPlatform.linux}),
  );

  // The window said "downloads continue in the background", and then the step
  // held the person until they opened the store again.
  testWidgets(
    'a running chat download lets the person move on and unlocks Start when done',
    (tester) async {
      const running = DownloadProgress(
        active: true,
        repoId: 'maker/chat-GGUF',
        filename: 'chat-Q4_K_M.gguf',
        totalBytes: 100,
        downloaded: 40,
        percent: 40,
      );
      final downloads = StreamController<List<DownloadProgress>>();
      addTearDown(downloads.close);
      final api = _Api();
      await pumpDesktopWizard(tester, api, downloads: downloads.stream);
      await tester.tap(find.byKey(const Key('setup_next')));
      await tester.pumpAndSettle();
      expect(nextButton(tester).onPressed, isNull);

      // The memory model alone is not something to chat with.
      downloads.add(const [
        DownloadProgress(
          active: true,
          repoId: 'nomic-ai/nomic-embed-text-v1.5-GGUF',
          filename: 'nomic-embed-text-v1.5.Q8_0.gguf',
          percent: 10,
        ),
      ]);
      await tester.pump();
      await tester.pump();
      expect(nextButton(tester).onPressed, isNull);

      downloads.add(const [running]);
      await tester.pump();
      await tester.pump();
      expect(find.byKey(const Key('setup_local_downloading')), findsOneWidget);
      expect(find.textContaining('%40'), findsOneWidget);
      expect(nextButton(tester).onPressed, isNotNull);

      // On the last page the progress is shown and Start waits for the file.
      await tapStep(tester, L10n.t('setup_step_check'));
      expect(find.byKey(const Key('setup_wait_for_download')), findsOneWidget);
      expect(find.byKey(const Key('setup_missing_required')), findsNothing);
      expect(nextButton(tester).onPressed, isNull);

      api.localModels = chatModel;
      downloads.add(const []);
      await tester.pumpAndSettle();
      expect(nextButton(tester).onPressed, isNotNull);
      expect(tester.takeException(), isNull);
      await tester.pumpWidget(const SizedBox.shrink());
    },
    variant: TargetPlatformVariant({TargetPlatform.linux}),
  );

  testWidgets(
    'a chat download that stopped says why, blocks again and can be given up',
    (tester) async {
      final api = _Api();
      await pumpDesktopWizard(
        tester,
        api,
        downloads: Stream.value(const [
          DownloadProgress(
            active: true,
            repoId: 'maker/chat-GGUF',
            filename: 'chat.gguf',
            percent: 40,
            error: 'Not enough space on the disk.',
          ),
        ]),
      );
      await tester.tap(find.byKey(const Key('setup_next')));
      await tester.pumpAndSettle();
      expect(find.text('Not enough space on the disk.'), findsOneWidget);
      expect(find.byKey(const Key('setup_download_resume')), findsOneWidget);
      expect(nextButton(tester).onPressed, isNull);
      await tester.tap(find.byKey(const Key('setup_download_cancel')));
      await tester.pumpAndSettle();
      expect(api.cancelledDownloads, ['maker/chat-GGUF/chat.gguf']);
      expect(tester.takeException(), isNull);
      await tester.pumpWidget(const SizedBox.shrink());
    },
    variant: TargetPlatformVariant({TargetPlatform.linux}),
  );

  testWidgets(
    'a saved provider counts as connected only after it has answered',
    (tester) async {
      final api = _Api()
        ..active = 'Groq'
        ..testResult = {'connected': false, 'error': 'This key was not accepted.'};
      await pumpDesktopWizard(
        tester,
        api,
        providers: const [
          ProviderConfig(type: 'groq', name: 'Groq', model: 'm', enabled: true),
        ],
      );
      await tester.tap(find.byKey(const Key('setup_next')));
      await tester.pumpAndSettle();
      await tester.tap(find.byKey(const ValueKey('setup_connection_api')));
      await tester.pumpAndSettle();
      expect(
        find.text(L10n.t('setup_provider_unverified', {'name': 'Groq'})),
        findsOneWidget,
      );
      await tester.tap(find.byKey(const Key('setup_provider_check')));
      await tester.pumpAndSettle();
      expect(find.textContaining('This key was not accepted.'), findsOneWidget);
      expect(find.byKey(const Key('setup_provider_edit')), findsOneWidget);
      // Offline is a fair reason to go on, so nothing is locked.
      expect(nextButton(tester).onPressed, isNotNull);

      api.testResult = {'connected': true, 'error': ''};
      await tester.tap(find.byKey(const Key('setup_provider_check')));
      await tester.pumpAndSettle();
      expect(
        find.text(L10n.t('setup_provider_connected', {'name': 'Groq'})),
        findsOneWidget,
      );
      expect(find.byKey(const Key('setup_provider_check')), findsNothing);
      expect(tester.takeException(), isNull);
      await tester.pumpWidget(const SizedBox.shrink());
    },
    variant: TargetPlatformVariant({TargetPlatform.linux}),
  );

  testWidgets(
    'a downloaded local chat model satisfies the required step',
    (tester) async {
      final api = _Api(
        localModels: [
          const LocalModel(
            repoId: 'chat',
            filename: 'chat.gguf',
            size: 1,
            path: '/test/chat.gguf',
            isEmbedding: false,
          ),
        ],
      );
      await pumpDesktopWizard(tester, api);
      await tester.tap(find.byKey(const Key('setup_next')));
      await tester.pumpAndSettle();
      await tester.tap(find.byKey(const Key('setup_next')));
      await tester.pumpAndSettle();
      expect(nextButton(tester).onPressed, isNotNull);
      await tapStep(tester, L10n.t('setup_step_check'));
      expect(find.byKey(const Key('setup_missing_required')), findsNothing);
      expect(nextButton(tester).onPressed, isNotNull);
      expect(tester.takeException(), isNull);
      await tester.pumpWidget(const SizedBox.shrink());
    },
    variant: TargetPlatformVariant({TargetPlatform.linux}),
  );

  ProviderContainer containerOf(WidgetTester tester) =>
      ProviderScope.containerOf(
        tester.element(find.byType(SetupWizardOverlay)),
      );

  testWidgets(
    'as soon as a model can answer, the setup can be left for a chat',
    (tester) async {
      final api = _Api();
      await pumpDesktopWizard(tester, api);
      expect(find.byKey(const Key('setup_finish_now')), findsNothing);
      await tester.pumpWidget(const SizedBox.shrink());

      api.localModels = chatModel;
      await pumpDesktopWizard(tester, api);
      final container = containerOf(tester);
      await tester.tap(find.byKey(const Key('setup_next')));
      await tester.pumpAndSettle();
      await tester.tap(find.byKey(const Key('setup_finish_now')));
      await tester.pumpAndSettle();
      expect(api.completed, true);
      expect(api.activated, ['']);
      expect(api.prompt, isNotEmpty);
      // The memory page was never opened, so nobody declined its model.
      expect(api.memoryDeclined, false);
      expect(container.read(afterSetupProvider), AfterSetup.chat);
      expect(find.byKey(const Key('setup_next')), findsNothing);
      expect(tester.takeException(), isNull);
      await tester.pumpWidget(const SizedBox.shrink());
    },
    variant: TargetPlatformVariant({TargetPlatform.linux}),
  );

  testWidgets(
    'passing the memory page without its model is an answer',
    (tester) async {
      final api = _Api(localModels: chatModel);
      await pumpDesktopWizard(tester, api);
      await tapStep(tester, L10n.t('setup_step_embedding'));
      await tester.tap(find.byKey(const Key('setup_finish_now')));
      await tester.pumpAndSettle();
      expect(api.completed, true);
      expect(api.memoryDeclined, true);
      await tester.pumpWidget(const SizedBox.shrink());
    },
    variant: TargetPlatformVariant({TargetPlatform.linux}),
  );

  testWidgets(
    'a setup that was closed half way goes on at its page with its answers',
    (tester) async {
      final api = _Api(localModels: chatModel);
      await pumpDesktopWizard(tester, api);
      await tapStep(tester, L10n.t('theme_dark'));
      await tapStep(tester, L10n.t('setup_step_persona'));
      await tester.enterText(find.byType(TextField).first, 'Ada');
      await tester.pumpAndSettle();
      final prefs = containerOf(tester).read(prefsProvider);
      expect(prefs.getString('memo_theme_mode'), 'dark');
      final draft = prefs.getString(setupDraftPrefsKey)!;
      await tester.pumpWidget(const SizedBox.shrink());

      await pumpDesktopWizard(
        tester,
        api,
        saved: {setupDraftPrefsKey: draft},
      );
      expect(find.text('Ada'), findsOneWidget);
      await tester.tap(find.byKey(const Key('setup_finish_now')));
      await tester.pumpAndSettle();
      expect(api.prompt, contains('Ada'));
      await tester.pumpWidget(const SizedBox.shrink());
    },
    variant: TargetPlatformVariant({TargetPlatform.linux}),
  );

  testWidgets(
    'the reply-model page is found again once the mail account is known',
    (tester) async {
      final draft = const SetupDraft(step: SetupStepId.mailModel).encode();
      final api = _Api(localModels: chatModel);
      await pumpDesktopWizard(
        tester,
        api,
        saved: {setupDraftPrefsKey: draft},
      );
      expect(find.byKey(const Key('setup_mail_gmail')), findsOneWidget);
      await tester.pumpWidget(const SizedBox.shrink());

      await pumpDesktopWizard(
        tester,
        api,
        mail: const [account],
        providers: const [writer],
        saved: {setupDraftPrefsKey: draft},
      );
      expect(
        find.byKey(const Key('setup_mail_model_required')),
        findsOneWidget,
      );
      await tester.pumpWidget(const SizedBox.shrink());
    },
    variant: TargetPlatformVariant({TargetPlatform.linux}),
  );

  testWidgets(
    'a setup started again can be cancelled, even without a model',
    (tester) async {
      final api = _Api()..prompt = 'my own prompt';
      await pumpDesktopWizard(tester, api, saved: {'memo_setup_rerun': true});
      await tester.tap(find.byKey(const Key('setup_cancel')));
      await tester.pumpAndSettle();
      expect(api.completed, true);
      expect(api.prompt, 'my own prompt');
      expect(api.memoryDeclined, false);
      expect(find.byKey(const Key('setup_next')), findsNothing);
      await tester.pumpWidget(const SizedBox.shrink());

      // A first setup has nothing to go back to.
      await pumpDesktopWizard(tester, _Api());
      expect(find.byKey(const Key('setup_cancel')), findsNothing);
      await tester.pumpWidget(const SizedBox.shrink());
    },
    variant: TargetPlatformVariant({TargetPlatform.linux}),
  );

  testWidgets(
    'on a phone-sized window the step counter opens the list of steps',
    (tester) async {
      await pumpDesktopWizard(
        tester,
        _Api(localModels: chatModel),
        size: const Size(360, 900),
      );
      expect(find.byType(ListTile), findsNothing);
      await tester.tap(find.byKey(const Key('setup_step_list')));
      await tester.pumpAndSettle();
      final tile = find.byKey(const ValueKey('setup_step_persona'));
      await tester.ensureVisible(tile);
      await tester.pumpAndSettle();
      await tester.tap(tile);
      await tester.pumpAndSettle();
      expect(find.text(L10n.t('setup_step_persona_desc')), findsOneWidget);
      expect(tester.takeException(), isNull);
      await tester.pumpWidget(const SizedBox.shrink());
    },
    variant: TargetPlatformVariant({TargetPlatform.linux}),
  );

  for (final locale in MemoLocale.values) {
    for (final size in [
      const Size(360, 900),
      const Size(1100, 900),
      const Size(1100, 600),
    ]) {
      final width = size.width;
      testWidgets(
        'setup subscriptions, draft and completion $locale at $size',
        (tester) async {
          final previous = L10n.locale;
          L10n.setLocale(locale);
          addTearDown(() => L10n.setLocale(previous));
          tester.view.physicalSize = size;
          tester.view.devicePixelRatio = 1;
          addTearDown(tester.view.reset);
          SharedPreferences.setMockInitialValues({});
          final prefs = await SharedPreferences.getInstance();
          final api = _Api();
          await tester.pumpWidget(
            ProviderScope(
              overrides: [
                prefsProvider.overrideWithValue(prefs),
                apiClientProvider.overrideWithValue(api),
                providerListProvider.overrideWith(_Providers.new),
                activeProviderTypeProvider.overrideWith(_Active.new),
                subscriptionsProvider.overrideWith(() => _Subs(api)),
                gpuInfoProvider.overrideWith((ref) async => const GPUInfo()),
                downloadProgressProvider.overrideWith(
                  (ref) => Stream.value(<DownloadProgress>[]),
                ),
              ],
              child: const MaterialApp(
                home: Scaffold(body: SetupWizardOverlay()),
              ),
            ),
          );
          await tester.pumpAndSettle();
          if (width > 800) {
            await tapStep(tester, L10n.t('theme_dark'));
          }
          Future<void> next() async {
            await tester.tap(find.byKey(const Key('setup_next')));
            await tester.pumpAndSettle();
            expect(tester.takeException(), isNull);
          }

          await next(); // language -> model
          for (final path in ['local', 'api', 'subscriptions']) {
            final choice = find.byKey(ValueKey('setup_connection_$path'));
            await tester.ensureVisible(choice);
            await tester.tap(choice);
            await tester.pumpAndSettle();
            expect(tester.takeException(), isNull);
          }
          final use = find.byKey(const Key('setup_use_subscription'));
          expect(tester.widget<FilledButton>(use).onPressed, isNull);
          final signIn = find.text(L10n.t('subs_sign_in'));
          await tester.ensureVisible(signIn);
          await tester.pumpAndSettle();
          await tester.tap(signIn);
          await tester.pumpAndSettle();
          expect(api.loginStarted, true);
          await tester.pump(const Duration(seconds: 2));
          await tester.pumpAndSettle();
          await tester.ensureVisible(use);
          await tester.pumpAndSettle();
          await tester.tap(use);
          await tester.pumpAndSettle();
          expect(api.active, 'Subscriptions');
          await next(); // model -> embedding
          expect(
            find.byKey(const Key('setup_embedding_skip_note')),
            findsOneWidget,
          );
          await next(); // embedding (skipped) -> persona
          final name = find.byType(TextField).first;
          await tester.enterText(name, 'Ada');
          await next(); // persona -> mail (optional)
          expect(find.byKey(const Key('setup_mail_gmail')), findsOneWidget);
          // Return to persona; the typed name survives.
          await tester.tap(find.byKey(const Key('setup_back')));
          await tester.pumpAndSettle();
          expect(find.text('Ada'), findsOneWidget);
          await next(); // -> mail
          await next(); // mail skipped -> decision model
          await next(); // decision skipped -> memory and learning
          await next(); // memory -> voice and images
          await next(); // voice and images skipped -> channels
          await next(); // channels skipped -> daily briefing
          await next(); // briefing skipped -> privacy and backup
          await next(); // privacy skipped -> summary
          await next(); // finish
          expect(api.completed, true);
          // The memory model was skipped, so Memo must not fetch it anyway.
          expect(api.memoryDeclined, true);
          expect(api.prompt, contains('Ada'));
          expect(prefs.getBool('memo_setup_complete'), true);
          // Never touched the language cards: what was on screen is the choice.
          expect(prefs.getString('memo_locale'), locale.name);
          expect(api.uiLanguage, locale.name);
          expect(find.byKey(const Key('setup_next')), findsNothing);
          expect(tester.takeException(), isNull);
          await tester.pumpWidget(const SizedBox.shrink());
        },
        variant: TargetPlatformVariant({TargetPlatform.linux}),
      );
    }
  }
}
