import 'dart:convert';
import 'dart:typed_data';

import 'package:dio/dio.dart';
import 'package:flutter/material.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:flutter/foundation.dart'
    show TargetPlatform, debugDefaultTargetPlatformOverride;
import 'package:flutter_test/flutter_test.dart';
import 'package:shared_preferences/shared_preferences.dart';

import 'package:memo_flutter/core/api_client.dart';
import 'package:memo_flutter/core/l10n.dart';
import 'package:memo_flutter/providers/auth_gate_provider.dart';
import 'package:memo_flutter/providers/chat_provider.dart';
import 'package:memo_flutter/providers/permissions_provider.dart';
import 'package:memo_flutter/providers/settings_provider.dart';
import 'package:memo_flutter/widgets/auth_gate_overlay.dart';

/// Stateful fake: records requests; answers login/create-admin from the
/// response map when stubbed (e.g. a 401), otherwise "logs in" by returning
/// a session and answering /api/version with 200 afterwards — the app flow
/// needs a version 200 right after setSessionToken + invalidate to close
/// the gate.
class _StatefulAuthAdapter implements HttpClientAdapter {
  _StatefulAuthAdapter(this.statusResponses);
  final Map<String, (int, Object?)> statusResponses;
  bool authed = false;
  final List<RequestOptions> requests = [];

  @override
  Future<ResponseBody> fetch(
    RequestOptions options,
    Stream<Uint8List>? requestStream,
    Future<void>? cancelFuture,
  ) async {
    requests.add(options);
    final stubbed = statusResponses[options.path];
    if (stubbed != null) {
      final (status, body) = stubbed;
      return _json(status, body);
    }
    if (options.path == '/api/auth/login' ||
        options.path == '/api/setup/create-admin') {
      authed = true;
      return _json(200, {'session_token': 'sess', 'role': 'admin'});
    }
    if (options.path == '/api/setup/create-device') {
      authed = true;
      return _json(200, {'token': 'dev-tok-123'});
    }
    if (options.path == '/api/version' && authed) return _json(200, {});
    return _json(500, null);
  }

  ResponseBody _json(int status, Object? body) => ResponseBody.fromString(
        body == null ? '' : jsonEncode(body),
        status,
        headers: {Headers.contentTypeHeader: [Headers.jsonContentType]},
      );

  @override
  void close({bool force = false}) {}
}

void main() {
  TestWidgetsFlutterBinding.ensureInitialized();

  Future<void> pump(WidgetTester tester, _StatefulAuthAdapter adapter) async {
    tester.view.physicalSize = const Size(1200, 1600);
    tester.view.devicePixelRatio = 1.0;
    addTearDown(tester.view.reset);
    SharedPreferences.setMockInitialValues({});
    final prefs = await SharedPreferences.getInstance();
    // Mirrors apiClientProvider in chat_provider.dart: the learned token is
    // persisted to prefs — without this the gate can never see the token it
    // just applied and would reopen on the next poll.
    final client = MemoApiClient(
      baseUrl: 'http://memo.test',
      onRemoteTokenLearned: (t) => prefs.setString('memo_remote_access_token', t),
    );
    client.dio.httpClientAdapter = adapter;
    await tester.pumpWidget(ProviderScope(
      overrides: [
        apiClientProvider.overrideWithValue(client),
        prefsProvider.overrideWithValue(prefs),
      ],
      child: const MaterialApp(
        home: Stack(children: [AuthGateOverlay()]),
      ),
    ));
    await tester.pump(); // StreamProvider ilk yield
    await tester.pump(const Duration(milliseconds: 50));
  }

  testWidgets('first run: decline -> gate closes, flag persisted', (tester) async {
    final adapter = _StatefulAuthAdapter({
      '/api/setup/status': (200, {'needs_setup': true, 'auth_mode': 'token'}),
    });
    await pump(tester, adapter);
    expect(find.text(L10n.t('auth_gate_other_devices_question')), findsOneWidget);
    await tester.tap(find.text(L10n.t('auth_gate_other_devices_no')));
    await tester.pumpAndSettle();
    final prefs = await SharedPreferences.getInstance();
    expect(prefs.getBool(authSetupDoneKey), isTrue);
  });

  // "No data ever leaves it" was untrue: an official build shares a daily summary.
  testWidgets('first run: says what is shared and shows the details before signing in', (tester) async {
    final adapter = _StatefulAuthAdapter({
      '/api/setup/status': (200, {'needs_setup': true, 'auth_mode': 'token'}),
    });
    await pump(tester, adapter);
    expect(find.text(L10n.t('auth_gate_privacy_note')), findsOneWidget);
    await tester.tap(find.byKey(const Key('auth_gate_telemetry_details')));
    await tester.pumpAndSettle();
    expect(find.text(L10n.t('telemetry_never_title')), findsOneWidget);
    // The backend answers nothing yet, so nothing is offered that would fail.
    expect(find.byKey(const Key('telemetryPreviewToggle')), findsNothing);
    await tester.tap(find.text(L10n.t('close')));
    await tester.pumpAndSettle();
    expect(find.text(L10n.t('auth_gate_other_devices_question')), findsOneWidget);
  });

  testWidgets('first run: connect-to-remote option opens the server dialog', (tester) async {
    final adapter = _StatefulAuthAdapter({
      '/api/setup/status': (200, {'needs_setup': true, 'auth_mode': 'token'}),
    });
    await pump(tester, adapter);
    await tester.tap(find.text(L10n.t('auth_gate_connect_remote')));
    await tester.pumpAndSettle();
    expect(find.text(L10n.t('auth_gate_join_remote')), findsOneWidget);
    expect(find.text(L10n.t('remote_backend_url_field_label')), findsOneWidget);
  });

  testWidgets('login gate: connect-to-remote link opens the server dialog', (tester) async {
    final adapter = _StatefulAuthAdapter({
      '/api/setup/status': (200, {'needs_setup': false, 'auth_mode': 'password'}),
    });
    await pump(tester, adapter);
    await tester.tap(find.text(L10n.t('auth_gate_join_remote')));
    await tester.pumpAndSettle();
    expect(find.text(L10n.t('remote_backend_url_field_label')), findsOneWidget);
  });

  testWidgets('first run: password setup flow creates admin and closes gate', (tester) async {
    final adapter = _StatefulAuthAdapter({
      '/api/setup/status': (200, {'needs_setup': true, 'auth_mode': 'token'}),
    });
    await pump(tester, adapter);
    await tester.tap(find.text(L10n.t('auth_gate_other_devices_yes')));
    await tester.pumpAndSettle();
    await tester.tap(find.text(L10n.t('auth_gate_method_password')));
    await tester.pumpAndSettle();
    await tester.enterText(find.byType(TextField).at(0), 'admin');
    await tester.enterText(find.byType(TextField).at(1), 'long-password-1');
    await tester.enterText(find.byType(TextField).at(2), 'long-password-1');
    await tester.tap(find.text(L10n.t('auth_gate_create')));
    await tester.pumpAndSettle();
    expect(
      adapter.requests.any((r) => r.path == '/api/setup/create-admin'),
      isTrue,
    );
    // gate kapandı (ok) — AuthGateOverlay boş döndü
    expect(find.text(L10n.t('auth_gate_other_devices_question')), findsNothing);
  });

  // Regression test for the reported bug: the token-only first-run choice
  // used to call the authenticated /api/remote-access + /api/remote-access/
  // devices endpoints as its very first network calls, with no credential
  // yet — 401s from any non-loopback client. It must go through the single
  // unauthenticated /api/setup/create-device endpoint instead, and never
  // touch the authenticated pair during setup.
  testWidgets('first run: token-only setup flow calls create-device, not remote-access', (tester) async {
    final adapter = _StatefulAuthAdapter({
      '/api/setup/status': (200, {'needs_setup': true, 'auth_mode': 'token'}),
    });
    await pump(tester, adapter);
    await tester.tap(find.text(L10n.t('auth_gate_other_devices_yes')));
    await tester.pumpAndSettle();
    await tester.tap(find.text(L10n.t('auth_gate_method_token')));
    await tester.pumpAndSettle();
    await tester.tap(find.text(L10n.t('auth_gate_generate_token')));
    await tester.pumpAndSettle();

    expect(
      adapter.requests.any((r) => r.path == '/api/setup/create-device'),
      isTrue,
    );
    expect(
      adapter.requests.any((r) =>
          r.path == '/api/remote-access' || r.path == '/api/remote-access/devices'),
      isFalse,
    );
    // step 2: generated token shown, ready to be pasted back in.
    expect(find.text('dev-tok-123'), findsOneWidget);
  });

  testWidgets('setup mismatch: password confirmation error shown, no request', (tester) async {
    final adapter = _StatefulAuthAdapter({
      '/api/setup/status': (200, {'needs_setup': true, 'auth_mode': 'token'}),
    });
    await pump(tester, adapter);
    await tester.tap(find.text(L10n.t('auth_gate_other_devices_yes')));
    await tester.pumpAndSettle();
    await tester.enterText(find.byType(TextField).at(0), 'admin');
    await tester.enterText(find.byType(TextField).at(1), 'pw1');
    await tester.enterText(find.byType(TextField).at(2), 'pw2');
    await tester.tap(find.text(L10n.t('auth_gate_create')));
    await tester.pumpAndSettle();
    expect(find.text(L10n.t('auth_gate_error_password_mismatch')), findsOneWidget);
    expect(
      adapter.requests.any((r) => r.path == '/api/setup/create-admin'),
      isFalse,
    );
  });

  testWidgets('first run: a short password is explained and not sent', (tester) async {
    final adapter = _StatefulAuthAdapter({
      '/api/setup/status': (200, {'needs_setup': true, 'auth_mode': 'token'}),
    });
    await pump(tester, adapter);
    await tester.tap(find.text(L10n.t('auth_gate_other_devices_yes')));
    await tester.pumpAndSettle();
    // On the computer Memo runs on (or with an older server) no code is asked.
    expect(find.text(L10n.t('auth_gate_setup_code')), findsNothing);
    await tester.enterText(find.byType(TextField).at(0), 'admin');
    await tester.enterText(find.byType(TextField).at(1), '12345');
    await tester.enterText(find.byType(TextField).at(2), '12345');
    await tester.tap(find.text(L10n.t('auth_gate_create')));
    await tester.pumpAndSettle();
    expect(find.text(L10n.t('friendly_error_password_too_short')), findsOneWidget);
    expect(adapter.requests.any((r) => r.path == '/api/setup/create-admin'), isFalse);
  });

  testWidgets('first run on another device: asks for the setup code and sends it',
      (tester) async {
    final adapter = _StatefulAuthAdapter({
      '/api/setup/status': (200, {
        'needs_setup': true,
        'auth_mode': 'token',
        'setup_code_required': true,
      }),
    });
    await pump(tester, adapter);
    await tester.tap(find.text(L10n.t('auth_gate_other_devices_yes')));
    await tester.pumpAndSettle();
    await tester.enterText(find.byType(TextField).at(0), 'admin');
    await tester.enterText(find.byType(TextField).at(1), 'long-password-1');
    await tester.enterText(find.byType(TextField).at(2), 'long-password-1');
    await tester.tap(find.text(L10n.t('auth_gate_create')));
    await tester.pumpAndSettle();
    expect(find.text(L10n.t('friendly_error_setup_code_required')), findsOneWidget);
    expect(adapter.requests.any((r) => r.path == '/api/setup/create-admin'), isFalse);

    await tester.enterText(find.byType(TextField).at(3), 'ABCD-2345');
    await tester.tap(find.text(L10n.t('auth_gate_create')));
    await tester.pumpAndSettle();
    final sent = adapter.requests
        .firstWhere((r) => r.path == '/api/setup/create-admin');
    expect((sent.data as Map)['setup_code'], 'ABCD-2345');
  });

  testWidgets('first run on another device: a wrong code is named as such',
      (tester) async {
    final adapter = _StatefulAuthAdapter({
      '/api/setup/status': (200, {
        'needs_setup': true,
        'auth_mode': 'token',
        'setup_code_required': true,
      }),
      '/api/setup/create-device': (403, {
        'error': 'The setup code is wrong.',
        'code': 'setup_code_wrong',
      }),
    });
    await pump(tester, adapter);
    await tester.tap(find.text(L10n.t('auth_gate_other_devices_yes')));
    await tester.pumpAndSettle();
    await tester.tap(find.text(L10n.t('auth_gate_method_token')));
    await tester.pumpAndSettle();
    await tester.enterText(find.byType(TextField).at(0), 'AAAA-AAAA');
    await tester.tap(find.text(L10n.t('auth_gate_generate_token')));
    await tester.pumpAndSettle();
    expect(find.text(L10n.t('friendly_error_setup_code_wrong')), findsOneWidget);
  });

  testWidgets('login gate: bad password shows error', (tester) async {
    final adapter = _StatefulAuthAdapter({
      '/api/setup/status': (200, {'needs_setup': false, 'auth_mode': 'password'}),
      '/api/auth/login': (401, null),
    });
    await pump(tester, adapter);
    expect(find.text(L10n.t('auth_gate_other_devices_question')), findsNothing);
    await tester.enterText(find.byType(TextField).at(0), 'admin');
    await tester.enterText(find.byType(TextField).at(1), 'wrong');
    await tester.tap(find.widgetWithText(ElevatedButton, L10n.t('auth_gate_sign_in')));
    await tester.pumpAndSettle();
    expect(find.text(L10n.t('auth_gate_error_invalid_credentials')), findsOneWidget);
  });

  testWidgets('login gate: correct password closes gate', (tester) async {
    final adapter = _StatefulAuthAdapter({
      '/api/setup/status': (200, {'needs_setup': false, 'auth_mode': 'password'}),
    });
    await pump(tester, adapter);
    await tester.enterText(find.byType(TextField).at(0), 'admin');
    await tester.enterText(find.byType(TextField).at(1), 'pw');
    await tester.tap(find.widgetWithText(ElevatedButton, L10n.t('auth_gate_sign_in')));
    await tester.pumpAndSettle();
    expect(find.text(L10n.t('auth_gate_sign_in')), findsNothing);
  });

  testWidgets('login gate: remember me is checked by default -> remember:true',
      (tester) async {
    final adapter = _StatefulAuthAdapter({
      '/api/setup/status': (200, {'needs_setup': false, 'auth_mode': 'password'}),
    });
    await pump(tester, adapter);
    expect(find.text(L10n.t('auth_gate_remember_me')), findsOneWidget);
    await tester.enterText(find.byType(TextField).at(0), 'admin');
    await tester.enterText(find.byType(TextField).at(1), 'pw');
    await tester.tap(find.widgetWithText(ElevatedButton, L10n.t('auth_gate_sign_in')));
    await tester.pumpAndSettle();
    final login = adapter.requests
        .firstWhere((r) => r.path == '/api/auth/login');
    expect((login.data as Map)['remember'], isTrue,
        reason: 'the default-on "beni hatırla" must request the 30-day '
            'session lifetime, or the user is re-prompted daily');
  });

  testWidgets('login gate: unchecking remember me sends remember:false',
      (tester) async {
    final adapter = _StatefulAuthAdapter({
      '/api/setup/status': (200, {'needs_setup': false, 'auth_mode': 'password'}),
    });
    await pump(tester, adapter);
    await tester.tap(find.text(L10n.t('auth_gate_remember_me')));
    await tester.pump();
    await tester.enterText(find.byType(TextField).at(0), 'admin');
    await tester.enterText(find.byType(TextField).at(1), 'pw');
    await tester.tap(find.widgetWithText(ElevatedButton, L10n.t('auth_gate_sign_in')));
    await tester.pumpAndSettle();
    final login = adapter.requests
        .firstWhere((r) => r.path == '/api/auth/login');
    expect((login.data as Map)['remember'], isFalse);
  });

  testWidgets('loopback source: no login gate at all', (tester) async {
    final adapter = _StatefulAuthAdapter({
      '/api/setup/status': (200, {
        'needs_setup': false,
        'auth_mode': 'password',
        'loopback': true,
      }),
    });
    await pump(tester, adapter);
    expect(find.text(L10n.t('auth_gate_sign_in')), findsNothing,
        reason: 'the backend trusts loopback traffic without a credential — '
            'demanding a login here would ask for a password never checked');
    expect(find.text(L10n.t('auth_gate_other_devices_question')), findsNothing);
  });

  testWidgets('token mode: gateway via pasted token', (tester) async {
    final adapter = _StatefulAuthAdapter({
      '/api/setup/status': (200, {'needs_setup': false, 'auth_mode': 'token'}),
    });
    await pump(tester, adapter);
    await tester.enterText(find.byType(TextField).at(0), 'dev-tok');
    await tester.tap(find.widgetWithText(ElevatedButton, L10n.t('auth_gate_sign_in')));
    await tester.pumpAndSettle();
    expect(find.text(L10n.t('auth_gate_enter_token')), findsNothing);
  });

  // A token is the owner's. The pages hidden from the account that was signed in
  // here before stayed hidden from the owner.
  testWidgets('token mode: a token does not keep the rights of the account before', (tester) async {
    final adapter = _StatefulAuthAdapter({
      '/api/setup/status': (200, {'needs_setup': false, 'auth_mode': 'token'}),
    });
    await pump(tester, adapter);
    final prefs = await SharedPreferences.getInstance();
    await prefs.setString('memo_session_role', 'user');
    await saveMyPermissions(prefs, const AccountPermissions());
    expect(mayOpenPage(prefs, 3), isFalse);

    adapter.authed = true;
    await tester.enterText(find.byType(TextField).first, 'device-token');
    await tester.tap(find.widgetWithText(ElevatedButton, L10n.t('auth_gate_sign_in')));
    await tester.pumpAndSettle();
    expect(prefs.getString('memo_remote_access_token'), 'device-token');
    expect(mayOpenPage(prefs, 3), isTrue);
    expect(readMyPermissions(prefs), AccountPermissions.allTrue);
  });

  testWidgets('login gate shows which server it is connecting to', (tester) async {
    final adapter = _StatefulAuthAdapter({
      '/api/setup/status': (200, {'needs_setup': false, 'auth_mode': 'password'}),
    });
    await pump(tester, adapter);
    // apiClientProvider override in pump() uses baseUrl http://memo.test
    expect(find.text('http://memo.test'), findsOneWidget);
    expect(find.text(L10n.t('backend_unreachable_change_server')), findsOneWidget);
  });

  testWidgets('login gate can re-point the backend server', (tester) async {
    final adapter = _StatefulAuthAdapter({
      '/api/setup/status': (200, {'needs_setup': false, 'auth_mode': 'password'}),
    });
    // "Return to this computer's backend" is desktop-only — on a phone it
    // would reset to a loopback address that cannot answer. flutter_test
    // reports android by default, so pin the platform this case is about,
    // and clear it inside the body (testWidgets asserts every foundation
    // debug variable is null again before its own tear-downs run).
    debugDefaultTargetPlatformOverride = TargetPlatform.linux;
    await pump(tester, adapter);
    await tester.tap(find.text(L10n.t('backend_unreachable_change_server')));
    await tester.pumpAndSettle();
    debugDefaultTargetPlatformOverride = null;
    // The dialog (reused from BackendUnreachableView) is open — its
    // "return to local backend" action only exists there.
    expect(find.text(L10n.t('reset_to_local_backend')), findsOneWidget);
    expect(find.text(L10n.t('remote_backend_url_field_label')), findsOneWidget);
  });
}
