import 'dart:convert';
import 'dart:typed_data';

import 'package:dio/dio.dart';
import 'package:flutter/material.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:shared_preferences/shared_preferences.dart';

import 'package:memo_flutter/core/api_client.dart';
import 'package:memo_flutter/core/l10n.dart';
import 'package:memo_flutter/models/orchestra_config.dart';
import 'package:memo_flutter/models/provider_config.dart';
import 'package:memo_flutter/providers/auth_gate_provider.dart';
import 'package:memo_flutter/providers/chat_provider.dart';
import 'package:memo_flutter/providers/orchestra_provider.dart';
import 'package:memo_flutter/providers/provider_provider.dart';
import 'package:memo_flutter/providers/settings_provider.dart';
import 'package:memo_flutter/widgets/settings/only_this_computer_switch.dart';
import 'package:memo_flutter/widgets/words_destination_badge.dart';

/// Remembers the switch and can refuse to read or to save it.
class _Backend implements HttpClientAdapter {
  _Backend({this.enabled = false, this.readStatus = 200, this.saveStatus = 200});
  bool enabled;
  int readStatus;
  final int saveStatus;
  final saves = <bool>[];

  @override
  Future<ResponseBody> fetch(RequestOptions o, Stream<Uint8List>? r, Future<void>? c) async {
    var status = 404;
    if (o.path == '/api/privacy/only-this-computer') {
      status = o.method == 'PUT' ? saveStatus : readStatus;
      if (o.method == 'PUT') {
        final on = (o.data as Map)['enabled'] == true;
        saves.add(on);
        if (status == 200) enabled = on;
      }
    }
    return ResponseBody.fromString(
      jsonEncode({'enabled': enabled, 'local_model_on_this_computer': true}),
      status,
      headers: {
        Headers.contentTypeHeader: [Headers.jsonContentType],
      },
    );
  }

  @override
  void close({bool force = false}) {}
}

class _Providers extends ProviderListNotifier {
  @override
  Future<List<ProviderConfig>> build() async => const [
        ProviderConfig(type: 'claude', name: 'Claude', model: 'm', enabled: true),
      ];
}

class _Active extends ActiveProviderNotifier {
  _Active(this.name);
  final String name;
  @override
  Future<String> build() async => name;
}

class _NoOrchestra extends OrchestraConfigNotifier {
  @override
  Future<OrchestraConfig> build() async => const OrchestraConfig();
}

void main() {
  TestWidgetsFlutterBinding.ensureInitialized();

  Future<void> pump(WidgetTester tester, _Backend backend, {String active = 'Claude'}) async {
    SharedPreferences.setMockInitialValues({});
    final prefs = await SharedPreferences.getInstance();
    L10n.setLocale(MemoLocale.en);
    final client = MemoApiClient(baseUrl: 'http://memo.test');
    client.dio.httpClientAdapter = backend;
    await tester.pumpWidget(ProviderScope(
      overrides: [
        apiClientProvider.overrideWithValue(client),
        prefsProvider.overrideWithValue(prefs),
        authGateProvider.overrideWith(
          (ref) => Stream.value(const AuthGateInfo(AuthGateState.ok)),
        ),
        providerListProvider.overrideWith(_Providers.new),
        activeProviderTypeProvider.overrideWith(() => _Active(active)),
        activeChatCLIProviderProvider.overrideWith((ref) async => ''),
        orchestraConfigProvider.overrideWith(_NoOrchestra.new),
      ],
      child: const MaterialApp(
        home: Scaffold(
          body: Column(children: [OnlyThisComputerSwitch(), WordsDestinationBadge()]),
        ),
      ),
    ));
    await tester.pumpAndSettle();
    // The backend's answers arrive without a frame that waits for them.
    for (var i = 0; i < 4; i++) {
      await tester.pump(const Duration(milliseconds: 50));
    }
  }

  final toggle = find.byKey(const Key('onlyThisComputerToggle'));

  testWidgets('the badge names who receives the words, and a tap explains it', (tester) async {
    await pump(tester, _Backend());
    expect(find.text(L10n.t('dest_sent_to', {'vendor': 'Anthropic'})), findsOneWidget);
    await tester.tap(find.byType(WordsDestinationBadge));
    await tester.pump(const Duration(milliseconds: 500));
    expect(find.text(L10n.t('dest_sent_to_tip', {'vendor': 'Anthropic'})), findsOneWidget);
    await tester.pumpAndSettle(const Duration(seconds: 7));
  });

  testWidgets('the local model is on this computer', (tester) async {
    await pump(tester, _Backend(), active: '');
    expect(find.text(L10n.t('dest_here')), findsOneWidget);
  });

  testWidgets('nothing is claimed while the backend does not answer', (tester) async {
    await pump(tester, _Backend(readStatus: 500), active: '');
    expect(find.text(L10n.t('dest_here')), findsNothing);
    expect(find.byIcon(Icons.shield_outlined), findsNothing);
  });

  testWidgets('turning it on saves it, blocks the cloud model and says what to do', (tester) async {
    final backend = _Backend();
    await pump(tester, backend);
    expect(tester.widget<Switch>(toggle).value, isFalse);
    await tester.tap(toggle);
    await tester.pumpAndSettle();
    expect(backend.saves, [true]);
    expect(tester.widget<Switch>(toggle).value, isTrue);
    expect(find.text(L10n.t('dest_blocked')), findsOneWidget);
    expect(find.text(L10n.t('only_here_needs_local')), findsOneWidget);
  });

  testWidgets('a change that was not saved is not shown as saved', (tester) async {
    await pump(tester, _Backend(saveStatus: 500));
    await tester.tap(toggle);
    await tester.pumpAndSettle();
    expect(tester.widget<Switch>(toggle).value, isFalse);
    expect(find.textContaining('Could not save this'), findsOneWidget);
  });

  testWidgets('a failed read is not shown as "off"', (tester) async {
    final backend = _Backend(enabled: true, readStatus: 500);
    await pump(tester, backend);
    expect(toggle, findsNothing);
    expect(find.text(L10n.t('only_here_unknown')), findsOneWidget);
    backend.readStatus = 200;
    await tester.tap(find.text(L10n.t('retry')));
    await tester.pumpAndSettle();
    expect(tester.widget<Switch>(toggle).value, isTrue);
  });

  testWidgets('a backend from before the switch shows none', (tester) async {
    await pump(tester, _Backend(readStatus: 404));
    expect(toggle, findsNothing);
    expect(find.text(L10n.t('only_here_title')), findsNothing);
  });
}
