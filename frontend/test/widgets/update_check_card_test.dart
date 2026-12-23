import 'dart:convert';
import 'dart:typed_data';

import 'package:dio/dio.dart';
import 'package:flutter/material.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:shared_preferences/shared_preferences.dart';

import 'package:memo_flutter/core/api_client.dart';
import 'package:memo_flutter/core/l10n.dart';
import 'package:memo_flutter/models/app_update.dart';
import 'package:memo_flutter/providers/chat_provider.dart';
import 'package:memo_flutter/providers/settings_provider.dart';
import 'package:memo_flutter/providers/update_provider.dart';
import 'package:memo_flutter/widgets/settings/update_check_card.dart';
import 'package:memo_flutter/widgets/update_dialog.dart';

class _Backend implements HttpClientAdapter {
  Map<String, dynamic> check = {};
  int status = 200;
  final List<RequestOptions> requests = [];

  @override
  Future<ResponseBody> fetch(
    RequestOptions options,
    Stream<Uint8List>? requestStream,
    Future<void>? cancelFuture,
  ) async {
    requests.add(options);
    return ResponseBody.fromString(
      jsonEncode(check),
      status,
      headers: {
        Headers.contentTypeHeader: [Headers.jsonContentType],
      },
    );
  }

  @override
  void close({bool force = false}) {}
}

void main() {
  Future<_Backend> pump(
    WidgetTester tester, {
    AppUpdateInfo? atStart,
    Map<String, Object> prefs = const {},
  }) async {
    L10n.setLocale(MemoLocale.en);
    SharedPreferences.setMockInitialValues(prefs);
    final stored = await SharedPreferences.getInstance();
    final backend = _Backend();
    final client = MemoApiClient(baseUrl: 'http://memo.test');
    client.dio.httpClientAdapter = backend;
    await tester.pumpWidget(ProviderScope(
      overrides: [
        apiClientProvider.overrideWithValue(client),
        prefsProvider.overrideWithValue(stored),
        updateInfoProvider.overrideWith((ref) async => atStart),
      ],
      child: const MaterialApp(home: Scaffold(body: UpdateCheckCard())),
    ));
    await tester.pumpAndSettle();
    return backend;
  }

  testWidgets('a Memo of the system says who updates it and asks nobody',
      (tester) async {
    final backend = await pump(tester,
        atStart: const AppUpdateInfo(current: 'V5.3.0', latest: 'V5.3.0', mode: 'system'));
    expect(find.text(L10n.t('about_update_by_system')), findsOneWidget);
    expect(find.text(L10n.t('about_update_check')), findsNothing);
    expect(backend.requests, isEmpty);
  });

  testWidgets('says that Memo is up to date, and asks the server afresh',
      (tester) async {
    final backend = await pump(tester);
    expect(find.text(L10n.t('about_update_never')), findsOneWidget);
    backend.check = {
      'current': 'V5.3.0',
      'latest': 'V5.3.0',
      'available': false,
      'checked_at': 1760000000,
    };
    await tester.tap(find.text(L10n.t('about_update_check')));
    await tester.pumpAndSettle();
    expect(backend.requests.single.path, '/api/update/check');
    expect(backend.requests.single.queryParameters['force'], '1');
    expect(find.text(L10n.t('about_update_up_to_date')), findsOneWidget);
    expect(find.textContaining('2025'), findsOneWidget, reason: 'when it was checked');
  });

  testWidgets('a check that could not reach the server does not say "up to date"',
      (tester) async {
    final backend = await pump(tester);
    backend.check = {'current': 'V5.3.0', 'error': 'dial tcp: no such host'};
    await tester.tap(find.text(L10n.t('about_update_check')));
    await tester.pumpAndSettle();
    expect(find.text(L10n.t('about_update_check_failed')), findsOneWidget);
    expect(find.text(L10n.t('about_update_up_to_date')), findsNothing);
  });

  testWidgets('opens the update window for a new version', (tester) async {
    final backend = await pump(tester);
    backend.check = {'current': 'V5.3.0', 'latest': 'V5.4.0', 'available': true};
    await tester.tap(find.text(L10n.t('about_update_check')));
    await tester.pumpAndSettle();
    expect(find.byType(AppUpdateDialog), findsOneWidget);
  });

  testWidgets('a skipped version can be offered again', (tester) async {
    await pump(
      tester,
      atStart: const AppUpdateInfo(
        current: 'V5.3.0',
        latest: 'V5.4.0',
        available: true,
      ),
      prefs: {skippedUpdateKey: 'V5.4.0'},
    );
    expect(find.text(L10n.t('about_update_skipped', {'version': 'V5.4.0'})),
        findsOneWidget);
    await tester.tap(find.text(L10n.t('about_update_unskip')));
    await tester.pumpAndSettle();
    expect(find.text(L10n.t('about_update_unskip')), findsNothing);
    final prefs = await SharedPreferences.getInstance();
    expect(prefs.getString(skippedUpdateKey), isNull);
  });
}
