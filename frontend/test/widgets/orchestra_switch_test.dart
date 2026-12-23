import 'dart:typed_data';

import 'package:dio/dio.dart';
import 'package:flutter/material.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:shared_preferences/shared_preferences.dart';

import 'package:memo_flutter/core/api_client.dart';
import 'package:memo_flutter/core/l10n.dart';
import 'package:memo_flutter/core/theme.dart';
import 'package:memo_flutter/models/orchestra_config.dart';
import 'package:memo_flutter/models/provider_config.dart';
import 'package:memo_flutter/providers/auth_gate_provider.dart';
import 'package:memo_flutter/providers/chat_provider.dart';
import 'package:memo_flutter/providers/orchestra_provider.dart';
import 'package:memo_flutter/providers/settings_provider.dart';
import 'package:memo_flutter/widgets/chat_input.dart';
import 'package:memo_flutter/widgets/orchestra_config_dialog.dart';

class _DownAdapter implements HttpClientAdapter {
  @override
  Future<ResponseBody> fetch(RequestOptions o, Stream<Uint8List>? r, Future<void>? c) async =>
      ResponseBody.fromString('{"error":"down"}', 503,
          headers: {Headers.contentTypeHeader: [Headers.jsonContentType]});
  @override
  void close({bool force = false}) {}
}

class _Api extends MemoApiClient {
  _Api(this.config) : super(baseUrl: 'http://memo.test') {
    dio.httpClientAdapter = _DownAdapter();
  }
  OrchestraConfig config;
  final saved = <bool>[];

  @override
  Future<OrchestraConfig> getOrchestraConfig() async => config;
  @override
  Future<void> updateOrchestraConfig(OrchestraConfig value) async {
    saved.add(value.enabled);
    config = value;
  }

  @override
  Future<List<ProviderConfig>> getProviders() async => const [];
}

const _local = OrchestraConfig(chiefType: 'local', chiefModel: 'local');

void main() {
  TestWidgetsFlutterBinding.ensureInitialized();
  late _Api api;
  late ProviderContainer container;

  Future<void> pump(WidgetTester tester, OrchestraConfig config) async {
    tester.view.physicalSize = const Size(1200, 900);
    tester.view.devicePixelRatio = 1;
    addTearDown(tester.view.reset);
    SharedPreferences.setMockInitialValues({});
    final prefs = await SharedPreferences.getInstance();
    L10n.setLocale(MemoLocale.en);
    api = _Api(config);
    container = ProviderContainer(overrides: [
      prefsProvider.overrideWithValue(prefs),
      apiClientProvider.overrideWithValue(api),
      authGateProvider.overrideWith((ref) => Stream.value(const AuthGateInfo(AuthGateState.ok))),
    ]);
    addTearDown(container.dispose);
    container.listen(authGateProvider, (_, _) {});
    await container.read(authGateProvider.future);
    await tester.pumpWidget(UncontrolledProviderScope(
      container: container,
      child: MaterialApp(
        theme: MemoTheme.themeData,
        home: const Scaffold(
          body: Column(mainAxisAlignment: MainAxisAlignment.end, children: [ChatInput()]),
        ),
      ),
    ));
    await tester.pumpAndSettle();
  }

  bool isOn() => container.read(orchestraConfigProvider).valueOrNull?.enabled ?? false;
  Finder off() => find.byTooltip(L10n.t('orchestra_toggle_off'));
  Finder on() => find.byTooltip(L10n.t('orchestra_toggle_on'));

  testWidgets('the first tap says what it does and costs, and only then turns it on', (tester) async {
    await pump(tester, _local);
    await tester.tap(off());
    await tester.pumpAndSettle();
    expect(find.text(L10n.t('orchestra_explain_body')), findsOneWidget);
    expect(api.saved, isEmpty);
    await tester.tap(find.text(L10n.t('cancel')));
    await tester.pumpAndSettle();
    expect(api.saved, isEmpty);

    await tester.tap(off());
    await tester.pumpAndSettle();
    await tester.tap(find.byKey(const Key('orchestra_explain_go')));
    await tester.pumpAndSettle();
    expect(api.saved, [true]);
    expect(isOn(), isTrue);
    expect(find.text(L10n.t('orchestra_on_note')), findsOneWidget);
  });

  testWidgets('a tap turns it off at once, and undo turns it on again', (tester) async {
    await pump(tester, _local.copyWith(enabled: true));
    await tester.tap(on());
    await tester.pumpAndSettle();
    expect(api.saved, [false]);
    expect(isOn(), isFalse);
    await tester.tap(find.text(L10n.t('chat_undo')));
    await tester.pumpAndSettle();
    expect(api.saved, [false, true]);
    expect(isOn(), isTrue);
  });

  testWidgets('without a usable model it leads to the settings, with the switch on', (tester) async {
    await pump(tester, const OrchestraConfig());
    await tester.tap(off());
    await tester.pumpAndSettle();
    expect(find.textContaining(L10n.t('orchestra_explain_setup')), findsOneWidget);
    await tester.tap(find.byKey(const Key('orchestra_explain_go')));
    await tester.pumpAndSettle();
    expect(find.byType(OrchestraConfigDialog), findsOneWidget);
    expect(tester.widget<Switch>(find.byType(Switch).first).value, isTrue);
    expect(api.saved, isEmpty, reason: 'on only once the models are chosen and saved');
  });

  testWidgets('its settings stay one long press away', (tester) async {
    await pump(tester, _local.copyWith(enabled: true));
    await tester.longPress(on());
    await tester.pumpAndSettle();
    expect(find.byType(OrchestraConfigDialog), findsOneWidget);
    expect(api.saved, isEmpty);
  });

  testWidgets('the attach buttons say why they are off', (tester) async {
    await pump(tester, _local.copyWith(enabled: true));
    expect(find.byTooltip(L10n.t('orchestra_not_available')), findsNWidgets(2));
    await tester.tap(on());
    await tester.pumpAndSettle();
    expect(find.byTooltip(L10n.t('orchestra_not_available')), findsNothing);
  });

  test('ready means: every model in use belongs to something that is set up', () {
    const claude = ProviderConfig(type: 'claude', name: 'Work', model: 'm', enabled: true);
    const off = ProviderConfig(type: 'claude', name: 'Work', model: 'm', enabled: false);
    const config = OrchestraConfig(chiefType: 'claude', chiefModel: 'm');
    expect(_local.isReady(const []), isTrue);
    expect(config.isReady(const [claude]), isTrue, reason: 'found by its type');
    expect(config.copyWith(chiefType: 'Work').isReady(const [claude]), isTrue);
    expect(config.isReady(const [off]), isFalse);
    expect(config.isReady(const []), isFalse);
    expect(
      config.copyWith(roles: const [RoleConfig(role: 'planner', enabled: true)]).isReady(const [claude]),
      isFalse,
    );
    expect(
      config.copyWith(roles: const [RoleConfig(role: 'planner')]).isReady(const [claude]),
      isTrue,
    );
  });
}
