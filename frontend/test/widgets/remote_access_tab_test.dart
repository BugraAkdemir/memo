import 'dart:convert';
import 'dart:typed_data';

import 'package:dio/dio.dart';
import 'package:flutter/material.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:shared_preferences/shared_preferences.dart';

import 'package:memo_flutter/core/api_client.dart';
import 'package:memo_flutter/core/l10n.dart';
import 'package:memo_flutter/providers/chat_provider.dart';
import 'package:memo_flutter/providers/settings_provider.dart';
import 'package:memo_flutter/widgets/settings/tabs/remote_access_tab.dart';

class _Backend implements HttpClientAdapter {
  final requests = <RequestOptions>[];

  /// What everything but the device list answers.
  Map<String, dynamic> answer = {'port': 8090};

  @override
  Future<ResponseBody> fetch(
    RequestOptions options,
    Stream<Uint8List>? requestStream,
    Future<void>? cancelFuture,
  ) async {
    requests.add(options);
    final Object body = options.path == '/api/remote-access/devices'
        ? const <Object>[]
        : answer;
    return ResponseBody.fromString(
      jsonEncode(body),
      200,
      headers: {
        Headers.contentTypeHeader: [Headers.jsonContentType],
      },
    );
  }

  @override
  void close({bool force = false}) {}
}

void main() {
  setUp(() => L10n.setLocale(MemoLocale.en));

  Future<_Backend> pump(
    WidgetTester tester,
    Map<String, dynamic> status, {
    double width = 900,
  }) async {
    SharedPreferences.setMockInitialValues({});
    final prefs = await SharedPreferences.getInstance();
    final backend = _Backend();
    final client = MemoApiClient(baseUrl: 'http://memo.test');
    client.dio.httpClientAdapter = backend;
    tester.view.physicalSize = Size(width, 3200);
    tester.view.devicePixelRatio = 1.0;
    addTearDown(tester.view.reset);
    await tester.pumpWidget(
      ProviderScope(
        overrides: [
          apiClientProvider.overrideWithValue(client),
          prefsProvider.overrideWithValue(prefs),
          remoteAccessProvider.overrideWith((ref) async => status),
        ],
        child: const MaterialApp(home: Scaffold(body: RemoteAccessTab())),
      ),
    );
    await tester.pumpAndSettle();
    return backend;
  }

  Map<String, dynamic> puts(_Backend backend) => Map<String, dynamic>.from(
    backend.requests.lastWhere((r) => r.method == 'PUT').data as Map,
  );

  testWidgets('a Memo nobody else can reach says so and offers nothing to turn off',
      (tester) async {
    await pump(tester, {
      'enabled': false,
      'running': true,
      'reach': 'local',
      'auth_mode': 'token',
      'addresses': ['http://127.0.0.1:8090'],
    });
    expect(find.text(L10n.t('remote_reach_local')), findsOneWidget);
    expect(find.text(L10n.t('remote_turn_off_btn')), findsNothing);
    expect(find.text(L10n.t('remote_transport_warning_banner')), findsNothing);
  });

  testWidgets('a public address is named as such, and one button ends it',
      (tester) async {
    final backend = await pump(tester, {
      'enabled': true,
      'reach': 'internet',
      'network_open': true,
      'can_sign_in': false,
      'auth_mode': 'token',
      'ngrok_mode': false,
      'tailscale_running': true,
      'tailscale_url': 'https://memo.example.ts.net',
      'addresses': ['http://192.168.1.5:8090', 'https://memo.example.ts.net'],
    });
    expect(find.text(L10n.t('remote_reach_internet')), findsOneWidget);
    expect(find.text(L10n.t('remote_reach_also_network')), findsOneWidget);
    expect(find.text(L10n.t('remote_signin_nobody')), findsOneWidget);
    // ngrok is not in use, so it does not look active and has no off switch.
    expect(find.text(L10n.t('remote_ngrok_stop_btn')), findsNothing);

    await tester.tap(find.text(L10n.t('remote_turn_off_btn')));
    await tester.pumpAndSettle();
    final sent = puts(backend);
    expect(sent['enabled'], isFalse);
    expect(sent['ngrok_mode'], isFalse, reason: 'turns everything off, not only ngrok');
  });

  testWidgets('the setup code is shown while there is no account and Memo is open',
      (tester) async {
    await pump(tester, {
      'enabled': true,
      'reach': 'network',
      'network_open': true,
      'can_sign_in': true,
      'auth_mode': 'token',
      'setup_code': 'ABCD-2345',
      'addresses': ['http://192.168.1.5:8090'],
    });
    expect(find.text('ABCD-2345'), findsOneWidget);
    expect(find.text(L10n.t('remote_setup_code_body')), findsOneWidget);
  });

  testWidgets('Tailscale stays private until public is chosen and confirmed',
      (tester) async {
    await pump(tester, {
      'enabled': false,
      'reach': 'local',
      'auth_mode': 'password',
      'can_sign_in': true,
      'addresses': <String>[],
    });
    RadioGroup<bool> choice() =>
        tester.widget<RadioGroup<bool>>(find.byType(RadioGroup<bool>));
    expect(choice().groupValue, isFalse);

    await tester.ensureVisible(find.text(L10n.t('remote_ts_public_title')));
    await tester.tap(find.text(L10n.t('remote_ts_public_title')));
    await tester.pumpAndSettle();
    expect(find.text(L10n.t('remote_ts_public_warning_title')), findsOneWidget);
    expect(find.text(L10n.t('remote_signin_password')), findsOneWidget,
        reason: 'says what protects the public address');
    await tester.tap(find.text(L10n.t('cancel')));
    await tester.pumpAndSettle();
    expect(choice().groupValue, isFalse);

    await tester.tap(find.text(L10n.t('remote_ts_public_title')));
    await tester.pumpAndSettle();
    await tester.tap(find.text(L10n.t('remote_ts_public_warning_confirm')));
    await tester.pumpAndSettle();
    expect(choice().groupValue, isTrue);
  });

  testWidgets('everything can be turned off while Tailscale waits for its login',
      (tester) async {
    final backend = await pump(tester, {
      'enabled': true,
      'reach': 'network',
      'network_open': true,
      'can_sign_in': true,
      'auth_mode': 'token',
      'addresses': ['http://192.168.1.5:8090'],
    });
    await tester.ensureVisible(find.text(L10n.t('remote_ts_start_btn')));
    await tester.tap(find.text(L10n.t('remote_ts_start_btn')));
    await tester.pump();
    await tester.pump(const Duration(milliseconds: 50));
    expect(find.text(L10n.t('remote_ts_starting')), findsOneWidget);

    backend.answer = {'enabled': false};
    await tester.ensureVisible(find.text(L10n.t('remote_turn_off_btn')));
    await tester.tap(find.text(L10n.t('remote_turn_off_btn')));
    await tester.pump();
    await tester.pump(const Duration(milliseconds: 50));
    expect(puts(backend)['enabled'], isFalse);

    // The wait for the login ends with it.
    await tester.pump(const Duration(seconds: 2));
    await tester.pumpAndSettle();
    expect(find.text(L10n.t('remote_ts_start_btn')), findsOneWidget);
  });

  testWidgets('what somebody chose before stays chosen', (tester) async {
    await pump(tester, {
      'enabled': false,
      'reach': 'local',
      'auth_mode': 'token',
      'tailscale_funnel': true,
      'addresses': <String>[],
    });
    expect(
      tester.widget<RadioGroup<bool>>(find.byType(RadioGroup<bool>)).groupValue,
      isTrue,
    );
  });

  testWidgets('the ngrok box stops ngrok only', (tester) async {
    final backend = await pump(tester, {
      'enabled': true,
      'reach': 'internet',
      'network_open': true,
      'can_sign_in': true,
      'auth_mode': 'password',
      'ngrok_mode': true,
      'ngrok_url': 'https://abc.ngrok.app',
      'addresses': ['https://abc.ngrok.app'],
    });
    expect(find.text(L10n.t('remote_signin_password')), findsOneWidget);
    await tester.tap(find.text(L10n.t('remote_ngrok_stop_btn')));
    await tester.pumpAndSettle();
    expect(puts(backend)['enabled'], isFalse);
    expect(puts(backend)['ngrok_mode'], isTrue);
  });

  for (final locale in MemoLocale.values) {
    testWidgets('the ngrok field has room on a phone (${locale.name})', (tester) async {
      L10n.setLocale(locale);
      await pump(tester, {'enabled': false, 'running': true, 'reach': 'local'}, width: 360);
      await tester.tap(find.text(L10n.t('remote_ngrok_advanced_title')));
      await tester.pumpAndSettle();
      final field = find.widgetWithText(TextField, L10n.t('remote_ngrok_token_field_label'));
      expect(tester.getSize(field).width, greaterThan(200));
      expect(tester.takeException(), isNull);
    });
  }

  testWidgets('an unreadable status is not reported as closed', (tester) async {
    await pump(tester, {'enabled': false});
    expect(find.text(L10n.t('remote_reach_unknown')), findsOneWidget);
    expect(find.text(L10n.t('remote_reach_local')), findsNothing);
  });
}
