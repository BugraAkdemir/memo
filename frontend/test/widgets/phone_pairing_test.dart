import 'dart:convert';
import 'dart:typed_data';

import 'package:dio/dio.dart';
import 'package:flutter/material.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:qr_flutter/qr_flutter.dart';

import 'package:memo_flutter/core/api_client.dart';
import 'package:memo_flutter/core/l10n.dart';
import 'package:memo_flutter/providers/chat_provider.dart';
import 'package:memo_flutter/widgets/settings/phone_pairing.dart';

class _Backend implements HttpClientAdapter {
  List<String> addresses = ['http://192.168.1.5:8090'];
  int putStatus = 200;
  final List<String> calls = [];

  @override
  Future<ResponseBody> fetch(
    RequestOptions options,
    Stream<Uint8List>? requestStream,
    Future<void>? cancelFuture,
  ) async {
    calls.add('${options.method} ${options.path}');
    final Object body = options.path == '/api/remote-access/devices'
        ? {'token': 'memo-0a1b2c'}
        : {'enabled': true, 'network_open': true, 'addresses': addresses};
    return ResponseBody.fromString(
      jsonEncode(body),
      options.method == 'PUT' ? putStatus : 200,
      headers: {
        Headers.contentTypeHeader: [Headers.jsonContentType],
      },
    );
  }

  @override
  void close({bool force = false}) {}
}

void main() {
  var changed = 0;

  Future<_Backend> pump(WidgetTester tester, Map<String, dynamic> status) async {
    L10n.setLocale(MemoLocale.en);
    changed = 0;
    tester.view.physicalSize = const Size(900, 1400);
    tester.view.devicePixelRatio = 1.0;
    addTearDown(tester.view.reset);
    final backend = _Backend();
    final client = MemoApiClient(baseUrl: 'http://memo.test');
    client.dio.httpClientAdapter = backend;
    await tester.pumpWidget(ProviderScope(
      overrides: [apiClientProvider.overrideWithValue(client)],
      child: MaterialApp(
        home: Scaffold(
          body: PhonePairingButton(status: status, onChanged: () => changed++),
        ),
      ),
    ));
    return backend;
  }

  testWidgets('asks once, opens the network and shows the code', (tester) async {
    final backend = await pump(tester, {'network_open': false, 'auth_mode': 'token'});
    await tester.tap(find.text(L10n.t('phone_pair_btn')));
    await tester.pumpAndSettle();
    expect(backend.calls, isEmpty, reason: 'nothing is opened before the answer');
    await tester.tap(find.text(L10n.t('phone_pair_ask_yes')));
    await tester.pumpAndSettle();

    // The device first: opening the network without one adds a "first device".
    expect(backend.calls, [
      'POST /api/remote-access/devices',
      'PUT /api/remote-access',
      'GET /api/remote-access',
    ]);
    expect(find.byType(QrImageView), findsOneWidget);
    expect(find.text('http://192.168.1.5:8090/#pair=memo-0a1b2c'), findsOneWidget);
    expect(find.text(L10n.t('phone_pair_secret_note')), findsOneWidget);
    expect(find.text(L10n.t('phone_pair_stays_open')), findsNothing, reason: 'the question said it');
    expect(tester.takeException(), isNull);

    await tester.tap(find.text(L10n.t('close')));
    await tester.pumpAndSettle();
    expect(changed, 1);
  });

  testWidgets('"cancel" leaves Memo closed', (tester) async {
    final backend = await pump(tester, {'network_open': false, 'auth_mode': 'token'});
    await tester.tap(find.text(L10n.t('phone_pair_btn')));
    await tester.pumpAndSettle();
    await tester.tap(find.text(L10n.t('cancel')));
    await tester.pumpAndSettle();
    expect(backend.calls, isEmpty);
    expect(find.byType(QrImageView), findsNothing);
  });

  testWidgets('with password sign-in the code is only the address', (tester) async {
    final backend =
        await pump(tester, {'network_open': true, 'auth_mode': 'password'});
    await tester.tap(find.text(L10n.t('phone_pair_btn')));
    await tester.pumpAndSettle();
    // Open already, perhaps only for a tunnel: the backend has to know that a
    // phone needs it now, or it closes the network together with the tunnel.
    expect(backend.calls, ['PUT /api/remote-access', 'GET /api/remote-access']);
    expect(find.text('http://192.168.1.5:8090'), findsOneWidget);
    expect(find.text(L10n.t('phone_pair_password_note')), findsOneWidget);
    expect(find.text(L10n.t('phone_pair_stays_open')), findsOneWidget);
  });

  // Both windows promised a sign-in that nobody is asked for in this mode, for a
  // network that stays open.
  testWidgets('without sign-in it says that everybody gets in', (tester) async {
    final backend =
        await pump(tester, {'network_open': false, 'auth_mode': 'none'});
    await tester.tap(find.text(L10n.t('phone_pair_btn')));
    await tester.pumpAndSettle();
    expect(find.text(L10n.t('phone_pair_ask_body_no_signin')), findsOneWidget);
    expect(find.text(L10n.t('phone_pair_ask_body')), findsNothing);
    await tester.tap(find.text(L10n.t('phone_pair_ask_yes')));
    await tester.pumpAndSettle();
    expect(backend.calls, ['PUT /api/remote-access', 'GET /api/remote-access']);
    expect(find.text(L10n.t('remote_signin_none')), findsOneWidget);
    expect(find.text(L10n.t('phone_pair_password_note')), findsNothing);
  });

  testWidgets('a restricted account still gets the address', (tester) async {
    final backend =
        await pump(tester, {'network_open': true, 'auth_mode': 'password'});
    backend.putStatus = 403;
    await tester.tap(find.text(L10n.t('phone_pair_btn')));
    await tester.pumpAndSettle();
    expect(find.text('http://192.168.1.5:8090'), findsOneWidget);
    expect(find.text(L10n.t('phone_pair_stays_open')), findsNothing);
  });

  testWidgets('a network that could not be opened shows no code', (tester) async {
    final backend =
        await pump(tester, {'network_open': false, 'auth_mode': 'password'});
    backend.putStatus = 403;
    await tester.tap(find.text(L10n.t('phone_pair_btn')));
    await tester.pumpAndSettle();
    await tester.tap(find.text(L10n.t('phone_pair_ask_yes')));
    await tester.pumpAndSettle();
    expect(backend.calls, ['PUT /api/remote-access']);
    expect(find.byType(QrImageView), findsNothing);
  });

  testWidgets('a computer without a network says so', (tester) async {
    final backend =
        await pump(tester, {'network_open': true, 'auth_mode': 'password'});
    backend.addresses = ['http://127.0.0.1:8090'];
    await tester.tap(find.text(L10n.t('phone_pair_btn')));
    await tester.pumpAndSettle();
    expect(find.text(L10n.t('phone_pair_no_address')), findsOneWidget);
    expect(find.byType(QrImageView), findsNothing);
  });
}
