import 'package:flutter/material.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:flutter_test/flutter_test.dart';

import 'package:memo_flutter/core/api_client.dart';
import 'package:memo_flutter/core/l10n.dart';
import 'package:memo_flutter/models/provider_config.dart';
import 'package:memo_flutter/providers/auth_gate_provider.dart';
import 'package:memo_flutter/providers/chat_provider.dart';
import 'package:memo_flutter/widgets/model_sources_card.dart';
import 'package:memo_flutter/widgets/provider_config_dialog.dart';
import 'package:memo_flutter/widgets/settings/tabs/cli_connections_tab.dart';

/// Both agents are installed; nothing is set up in Memo yet.
class _Api extends MemoApiClient {
  _Api(this.providers) : super(baseUrl: 'http://memo.test');

  List<ProviderConfig> providers;
  final saved = <ProviderConfig>[];
  bool failSave = false;

  @override
  Future<List<ProviderConfig>> getProviders() async => providers;
  @override
  Future<String> getActiveProvider() async => '';
  @override
  Future<List<String>> getEffortLevels(String type, {String? model}) async => [];
  @override
  Future<Map<String, dynamic>> getCLIStatus(String cliType) async =>
      {'installed': true, 'version': '1.0', 'binary_name': cliType};
  @override
  Future<void> updateProvider(ProviderConfig config) async {
    if (failSave) throw Exception('disk full');
    saved.add(config);
    providers = [...providers.where((p) => p.name != config.name), config];
  }
}

Future<void> _pump(WidgetTester tester, _Api api, Widget child, {Size size = const Size(900, 1600)}) async {
  L10n.setLocale(MemoLocale.en);
  tester.view.physicalSize = size;
  tester.view.devicePixelRatio = 1;
  addTearDown(tester.view.reset);
  await tester.pumpWidget(ProviderScope(
    overrides: [
      apiClientProvider.overrideWithValue(api),
      authGateProvider.overrideWith(
        (ref) => Stream.value(const AuthGateInfo(AuthGateState.ok)),
      ),
    ],
    // The gate is settled before the page reads the provider list.
    child: MaterialApp(
      home: Scaffold(
        body: Consumer(
          builder: (_, ref, _) => ref.watch(authGateProvider).hasValue ? child : const SizedBox(),
        ),
      ),
    ),
  ));
  await tester.pumpAndSettle();
}

void main() {
  group('CLI Connections', () {
    testWidgets('looking at the page adds no agent', (tester) async {
      final api = _Api([]);
      await _pump(tester, api, const CLIConnectionsTab());
      expect(find.text(L10n.t('cli_connections_installed', {'version': '1.0'})), findsNWidgets(2));
      expect(api.saved, isEmpty);
      expect(tester.widgetList<Switch>(find.byType(Switch)).map((s) => s.value), [false, false]);
      expect(find.text(L10n.t('cli_connections_use_desc')), findsNWidgets(2),
          reason: 'what an agent may do stands beside its switch');
    });

    testWidgets('the switch shows an agent in the model list and takes it out again', (tester) async {
      final api = _Api([]);
      await _pump(tester, api, const CLIConnectionsTab());
      await tester.tap(find.byType(Switch).first);
      await tester.pumpAndSettle();
      expect(api.saved.single.type, 'claude-code-cli');
      expect(api.saved.single.enabled, isTrue);
      expect(tester.widget<Switch>(find.byType(Switch).first).value, isTrue);

      await tester.tap(find.byType(Switch).first);
      await tester.pumpAndSettle();
      expect(api.saved.last.enabled, isFalse);
      expect(tester.widget<Switch>(find.byType(Switch).first).value, isFalse);
    });

    testWidgets('an agent that was switched off before stays off, and keeps its settings', (tester) async {
      final api = _Api([
        const ProviderConfig(type: 'codex-cli', name: 'My Codex', model: 'codex', effortLevel: 'high'),
      ]);
      await _pump(tester, api, const CLIConnectionsTab());
      expect(api.saved, isEmpty);
      await tester.tap(find.byType(Switch).last);
      await tester.pumpAndSettle();
      expect(api.saved.single.name, 'My Codex');
      expect(api.saved.single.effortLevel, 'high');
    });

    testWidgets('a failure is said next to the switch', (tester) async {
      final api = _Api([])..failSave = true;
      await _pump(tester, api, const CLIConnectionsTab());
      await tester.tap(find.byType(Switch).first);
      await tester.pumpAndSettle();
      expect(find.textContaining('disk full'), findsOneWidget);
      expect(tester.widget<Switch>(find.byType(Switch).first).value, isFalse);
    });
  });

  group('the comparison', () {
    testWidgets('names all four ways, says where the words go, and opens the others', (tester) async {
      final opened = <ModelSource>[];
      await _pump(
        tester,
        _Api([]),
        SingleChildScrollView(
          child: ModelSourcesCard(current: ModelSource.apiKey, onOpen: opened.add),
        ),
        size: const Size(360, 900),
      );
      expect(tester.takeException(), isNull);
      for (final key in ['source_local', 'source_api', 'source_subs', 'source_cli']) {
        expect(find.text(L10n.t(key)), findsOneWidget, reason: key);
      }
      expect(find.text(L10n.t('source_here')), findsOneWidget);
      expect(find.text(L10n.t('source_sent_to_vendor')), findsNWidgets(3));
      expect(find.text(L10n.t('source_api_btn')), findsNothing, reason: 'the person is there already');
      for (final source in [ModelSource.local, ModelSource.subscription, ModelSource.cliAgent]) {
        await tester.tap(find.byKey(Key('model_source_${source.name}')));
      }
      expect(opened, [ModelSource.local, ModelSource.subscription, ModelSource.cliAgent]);
    });

    testWidgets('stands above the form when a model is added from the chat', (tester) async {
      await _pump(tester, _Api([]), const ProviderConfigDialog(showSources: true));
      expect(find.byType(ModelSourcesCard), findsOneWidget);
    });
  });

  testWidgets('"Select" without a key says so inside the dialog', (tester) async {
    await _pump(tester, _Api([]), const ProviderConfigDialog());
    await tester.ensureVisible(find.text(L10n.t('select')));
    await tester.tap(find.text(L10n.t('select')));
    await tester.pumpAndSettle();
    expect(find.byType(SnackBar), findsNothing);
    expect(
      find.descendant(
        of: find.byType(ProviderConfigDialog),
        matching: find.text(L10n.t('enter_api_key_first')),
      ),
      findsOneWidget,
    );
  });

  test('names and hints follow the language of the interface', () {
    L10n.setLocale(MemoLocale.en);
    expect(ProviderDefaults.displayNames['custom'], 'Custom (OpenAI-compatible)');
    expect(ProviderDefaults.hint('openai'), contains('ChatGPT'));
    expect(ProviderDefaults.hint('no-such-type'), isNull);
    L10n.setLocale(MemoLocale.tr);
    expect(ProviderDefaults.displayNames['custom'], 'Özel (OpenAI uyumlu)');
    L10n.setLocale(MemoLocale.en);
    for (final type in ProviderDefaults.defaultModels.keys) {
      if (ProviderDefaults.isWebChatType(type)) continue;
      expect(ProviderDefaults.hint(type), isNotNull, reason: type);
    }
  });
}
