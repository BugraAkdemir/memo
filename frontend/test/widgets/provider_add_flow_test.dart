import 'package:flutter/material.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:memo_flutter/core/api_client.dart';
import 'package:memo_flutter/core/l10n.dart';
import 'package:memo_flutter/models/provider_config.dart';
import 'package:memo_flutter/models/provider_models.dart';
import 'package:memo_flutter/providers/chat_provider.dart';
import 'package:memo_flutter/widgets/provider_config_dialog.dart';
import 'package:memo_flutter/widgets/settings/tabs/providers_tab.dart';

const _wrongKey = 'This key was not accepted.';

/// A backend whose vendors accept every key that ends in "good".
class _Api extends MemoApiClient {
  _Api() : super(baseUrl: 'http://memo.test');

  final checked = <String>[];
  final activated = <String>[];
  final tried = <String>[];
  ProviderConfig? saved;
  Map<String, dynamic> tryResult = {'connected': true, 'error': ''};

  @override
  Future<List<String>> getEffortLevels(String type, {String? model}) async => [];
  @override
  Future<List<ProviderConfig>> getProviders() async => [if (saved != null) saved!];
  @override
  Future<String> getActiveProvider() async => activated.lastOrNull ?? '';
  @override
  Future<void> setActiveProvider(String type) async => activated.add(type);
  @override
  Future<void> updateProvider(ProviderConfig config) async => saved = config;
  String? renamedFrom;
  @override
  Future<void> renameProvider(String oldName, ProviderConfig config) async {
    renamedFrom = oldName;
    saved = config;
  }

  @override
  Future<Map<String, dynamic>> testProvider(ProviderConfig config) async {
    tried.add(config.model);
    return tryResult;
  }

  @override
  Future<Map<String, dynamic>> fetchProviderModels({
    required String type,
    required String apiKey,
    String? baseUrl,
  }) async {
    checked.add(type);
    if (!apiKey.endsWith('good')) {
      return {'status': 'error', 'code': 'key', 'error': _wrongKey};
    }
    return {
      'status': 'ok',
      'models': ['$type-new', '$type-old'],
      'default': '$type-new',
      'key_checked': true,
    };
  }
}

/// Opens the dialog the way its callers do and keeps what it closes with.
Future<List<String?>> _open(WidgetTester tester, _Api api, {ProviderConfig? existing}) async {
  final results = <String?>[];
  tester.view.physicalSize = const Size(900, 1600);
  tester.view.devicePixelRatio = 1;
  addTearDown(tester.view.reset);
  await tester.pumpWidget(
    ProviderScope(
      overrides: [apiClientProvider.overrideWithValue(api)],
      child: MaterialApp(
        home: Scaffold(
          body: Builder(
            builder: (context) => IconButton(
              icon: const Icon(Icons.add_box),
              onPressed: () async => results.add(
                await showDialog<String>(
                  context: context,
                  builder: (_) => ProviderConfigDialog(existing: existing),
                ),
              ),
            ),
          ),
        ),
      ),
    ),
  );
  await tester.tap(find.byIcon(Icons.add_box));
  await tester.pumpAndSettle();
  return results;
}

Finder _field(String label) => find.byWidgetPredicate(
      (w) => w is TextField && w.decoration?.labelText == label,
    );

Future<void> _pasteKey(WidgetTester tester, String key) async {
  await tester.enterText(_field(L10n.t('api_key_step2')), key);
  await tester.pump(const Duration(milliseconds: 700));
  await tester.pumpAndSettle();
}

Future<void> _press(WidgetTester tester, String label) async {
  await tester.ensureVisible(find.text(label));
  await tester.tap(find.text(label));
  await tester.pumpAndSettle();
}

String _model(WidgetTester tester) =>
    tester.widget<TextField>(_field(L10n.t('model_step3'))).controller!.text;

void main() {
  testWidgets('a pasted key picks its provider and model, and chats use it', (tester) async {
    final api = _Api();
    final results = await _open(tester, api);
    await _pasteKey(tester, 'gsk_good');

    expect(api.checked, ['groq'], reason: 'one check, for the vendor the key belongs to');
    expect(find.text(L10n.t('key_recognised', {'name': 'Groq'})), findsOneWidget);
    expect(find.text(L10n.t('key_works', {'count': '2'})), findsOneWidget);
    expect(_model(tester), 'groq-new');

    await _press(tester, L10n.t('save'));
    expect(results, ['Groq']);
    expect(api.saved?.type, 'groq');
    expect(api.saved?.model, 'groq-new');
    expect(api.activated, ['Groq']);
    expect(find.text(L10n.t('provider_now_in_use', {'name': 'Groq', 'model': 'groq-new'})), findsOneWidget);
    expect(api.tried, ['groq-new']);
    expect(tester.takeException(), isNull);
  });

  testWidgets('a wrong key is said in words and saved only when insisted on', (tester) async {
    final api = _Api();
    final results = await _open(tester, api);
    await _pasteKey(tester, 'sk-ant-bad-key');
    expect(find.text(_wrongKey), findsOneWidget);

    await _press(tester, L10n.t('save'));
    expect(results, isEmpty);
    expect(api.saved, isNull);
    expect(find.text('$_wrongKey ${L10n.t('provider_save_anyway_hint')}'), findsOneWidget);

    await _press(tester, L10n.t('provider_save_anyway'));
    expect(results, ['Anthropic Claude']);
    expect(api.saved?.model, 'claude-sonnet-5-6');
  });

  testWidgets('saving at once still waits for the check of the key', (tester) async {
    final api = _Api();
    final results = await _open(tester, api);
    await tester.enterText(_field(L10n.t('api_key_step2')), 'sk-proj-good');
    await tester.pump();
    await _press(tester, L10n.t('save'));
    expect(api.saved?.model, 'openai-new');
    expect(results, ['OpenAI']);
  });

  testWidgets('a model typed by hand is not replaced', (tester) async {
    final api = _Api();
    await _open(tester, api);
    await tester.enterText(_field(L10n.t('model_step3')), 'my-model');
    await _pasteKey(tester, 'sk-proj-good');
    expect(_model(tester), 'my-model');
  });

  testWidgets('no credit shows up after saving, when the provider is tried', (tester) async {
    final api = _Api()..tryResult = {'connected': false, 'error': 'No credit.'};
    await _open(tester, api);
    final container = ProviderScope.containerOf(
      tester.element(find.byType(ProviderConfigDialog)),
      listen: false,
    );
    await _pasteKey(tester, 'sk-proj-good');
    await _press(tester, L10n.t('save'));
    expect(
      container.read(errorMessageProvider),
      L10n.t('provider_saved_but_fails', {'name': 'OpenAI', 'e': 'No credit.'}),
    );
  });

  testWidgets('editing without touching the key asks nobody and switches nothing', (tester) async {
    final api = _Api();
    final results = await _open(
      tester,
      api,
      existing: const ProviderConfig(
        type: 'openai',
        name: 'Work',
        apiKey: 'sk-proj-bad',
        baseUrl: 'https://api.openai.com/v1',
        model: 'm',
        enabled: true,
      ),
    );
    await _press(tester, L10n.t('save'));
    expect(results, ['Work']);
    expect(api.checked, isEmpty);
    expect(api.activated, isEmpty);
    expect(api.tried, isEmpty);
  });

  testWidgets('another name renames the provider instead of copying it', (tester) async {
    final api = _Api();
    final results = await _open(
      tester,
      api,
      existing: const ProviderConfig(
        type: 'custom',
        name: 'Work',
        baseUrl: 'http://10.0.0.2/v1',
        model: 'm',
        enabled: true,
      ),
    );
    await tester.enterText(_field(L10n.t('display_name')), 'Office');
    await _press(tester, L10n.t('save'));
    expect(results, ['Office']);
    expect(api.renamedFrom, 'Work');
    expect(api.saved?.name, 'Office');
  });

  testWidgets('Subscriptions is known by its name and cannot be renamed', (tester) async {
    await _open(
      tester,
      _Api(),
      existing: const ProviderConfig(
        type: 'custom',
        name: kSubscriptionsProviderName,
        baseUrl: 'http://127.0.0.1:1/v1',
        model: 'm',
        enabled: true,
      ),
    );
    expect(_field(L10n.t('display_name')), findsNothing);
  });

  testWidgets('a failed connection test says why', (tester) async {
    final api = _Api()..tryResult = {'connected': false, 'error': 'No credit.'};
    await _open(tester, api);
    await _press(tester, L10n.t('test_connection'));
    expect(find.text(L10n.t('test_failed')), findsOneWidget);
    expect(find.text('No credit.'), findsOneWidget);
  });

  group('provider card', () {
    Future<_Api> pumpCard(WidgetTester tester, ProviderConfig p, {bool isActive = false}) async {
      final api = _Api();
      await tester.pumpWidget(
        ProviderScope(
          overrides: [apiClientProvider.overrideWithValue(api)],
          child: MaterialApp(
            home: Scaffold(body: ProviderCard(p: p, isActive: isActive)),
          ),
        ),
      );
      await tester.pumpAndSettle();
      return api;
    }

    testWidgets('says why the last call failed and offers to use it', (tester) async {
      final api = await pumpCard(
        tester,
        const ProviderConfig(type: 'openai', name: 'Work', model: 'm', enabled: true, error: _wrongKey),
      );
      expect(find.text(_wrongKey), findsOneWidget);
      expect(find.text(L10n.t('connected')), findsNothing);
      await tester.tap(find.text(L10n.t('provider_use_in_chat')));
      await tester.pumpAndSettle();
      expect(api.activated, ['Work']);
    });

    testWidgets('the one in use and CLI agents have no "use in chat"', (tester) async {
      await pumpCard(
        tester,
        const ProviderConfig(type: 'openai', name: 'Work', model: 'm', enabled: true),
        isActive: true,
      );
      expect(find.text(L10n.t('provider_use_in_chat')), findsNothing);
      await pumpCard(
        tester,
        const ProviderConfig(type: 'codex-cli', name: 'Codex', model: 'codex', enabled: true),
      );
      expect(find.text(L10n.t('provider_use_in_chat')), findsNothing);
    });
  });
}
