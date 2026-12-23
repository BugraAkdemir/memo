import 'dart:convert';
import 'dart:typed_data';

import 'package:dio/dio.dart';
import 'package:flutter/foundation.dart';
import 'package:flutter/material.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:shared_preferences/shared_preferences.dart';

import 'package:memo_flutter/core/api_client.dart';
import 'package:memo_flutter/core/l10n.dart';
import 'package:memo_flutter/providers/chat_provider.dart';
import 'package:memo_flutter/providers/settings_provider.dart';
import 'package:memo_flutter/widgets/settings/full_restart_dialog.dart';
import 'package:memo_flutter/widgets/settings/tabs/backup_restore_tab.dart';

typedef _Answer = (int, Object?) Function(RequestOptions options);

/// Answers each request through a function, so an answer can change between
/// two calls to the same endpoint. Unlisted endpoints answer 404.
class _Backend implements HttpClientAdapter {
  _Backend(this.answers);
  final Map<String, _Answer> answers;
  final requests = <RequestOptions>[];

  @override
  Future<ResponseBody> fetch(
    RequestOptions options,
    Stream<Uint8List>? requestStream,
    Future<void>? cancelFuture,
  ) async {
    requests.add(options);
    final (status, body) = answers[options.path]?.call(options) ?? (404, null);
    return ResponseBody.fromString(
      jsonEncode(body),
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
  setUp(() => L10n.setLocale(MemoLocale.en));

  Future<void> pump(
    WidgetTester tester,
    _Backend backend, {
    Widget child = const BackupRestoreTab(),
    Map<String, Object> prefs = const {},
  }) async {
    SharedPreferences.setMockInitialValues(prefs);
    final handle = await SharedPreferences.getInstance();
    final client = MemoApiClient(baseUrl: 'http://memo.test');
    client.dio.httpClientAdapter = backend;
    tester.view.physicalSize = const Size(900, 3000);
    tester.view.devicePixelRatio = 1.0;
    addTearDown(tester.view.reset);
    await tester.pumpWidget(
      ProviderScope(
        overrides: [
          apiClientProvider.overrideWithValue(client),
          prefsProvider.overrideWithValue(handle),
        ],
        child: MaterialApp(home: Scaffold(body: child)),
      ),
    );
    await tester.pumpAndSettle();
  }

  /// pumpAndSettle would wait forever for the spinner that turns while a
  /// restore is under way (also behind the questions it asks).
  Future<void> settle(WidgetTester tester) async {
    for (var i = 0; i < 4; i++) {
      await tester.pump(const Duration(milliseconds: 400));
    }
  }

  const copy = {
    'name': 'pre_import_20261223_101500.zip',
    'kind': 'before_restore',
    'created_at': '2026-12-23T10:15:00Z',
    'size': 3 * 1024 * 1024,
  };

  testWidgets('a restore asks first, and going on without a copy is a second question',
      (tester) async {
    final backend = _Backend({
      '/api/backups': (_) => (200, {
        'backups': [copy],
      }),
      '/api/backups/restore': (r) => (r.data as Map)['without_copy'] == true
          ? (200, {'status': 'ok'})
          : (409, {'error': 'disk full', 'code': 'safety_copy_failed'}),
    });
    await pump(tester, backend);
    Iterable<RequestOptions> restores() =>
        backend.requests.where((r) => r.path == '/api/backups/restore');

    expect(find.text(L10n.t('backup_copies_title')), findsOneWidget);
    expect(find.textContaining('3.0 MB'), findsOneWidget);
    await tester.tap(find.text(L10n.t('backup_copy_restore')));
    await tester.pumpAndSettle();
    expect(find.text(L10n.t('backup_restore_confirm_what')), findsOneWidget);
    expect(restores(), isEmpty, reason: 'nothing may be replaced before the answer');

    await tester.tap(find.text(L10n.t('backup_restore_confirm_btn')));
    await settle(tester);
    expect(find.text(L10n.t('backup_no_copy_title')), findsOneWidget);
    expect(find.byType(FullRestartDialog), findsNothing);

    await tester.tap(find.text(L10n.t('backup_no_copy_continue')));
    await settle(tester);
    expect(restores().length, 2);
    expect(find.byType(FullRestartDialog), findsOneWidget);
    expect(find.text(L10n.t('backup_restored_title')), findsOneWidget);
  });

  testWidgets('daily copies can be switched off, restored, and say what is wrong',
      (tester) async {
    var enabled = true;
    Map<String, Object?> state() => {
          'backups': [
            {...copy, 'name': 'auto_20261223_090000.zip', 'kind': 'automatic'},
          ],
          'auto': {'enabled': enabled, 'problem': enabled ? 'disk_full' : ''},
        };
    final backend = _Backend({
      '/api/backups': (r) {
        if (r.method == 'PUT') enabled = (r.data as Map)['auto'] == true;
        return (200, state());
      },
    });
    await pump(tester, backend);
    expect(find.textContaining(L10n.t('backup_copy_kind_auto')), findsOneWidget);
    expect(find.text(L10n.t('backup_auto_problem_disk')), findsOneWidget);
    expect(find.text(L10n.t('backup_copy_restore')), findsOneWidget);

    final daily = find.widgetWithText(SwitchListTile, L10n.t('backup_auto_title'));
    expect(tester.widget<SwitchListTile>(daily).value, isTrue);
    await tester.tap(daily);
    await tester.pumpAndSettle();
    expect(tester.widget<SwitchListTile>(daily).value, isFalse);
    expect(find.text(L10n.t('backup_auto_desc')), findsOneWidget);
  });

  testWidgets('saying no to a restore changes nothing', (tester) async {
    final backend = _Backend({
      '/api/backups': (_) => (200, {
        'backups': [copy],
      }),
    });
    await pump(tester, backend);
    await tester.tap(find.text(L10n.t('backup_copy_restore')));
    await tester.pumpAndSettle();
    await tester.tap(find.text(L10n.t('cancel')));
    await tester.pumpAndSettle();
    expect(
      backend.requests.where((r) => r.path == '/api/backups/restore'),
      isEmpty,
    );
  });

  testWidgets('a failed Drive backup is told, with what to do about it',
      (tester) async {
    await pump(
      tester,
      _Backend({
        '/api/sync/auth': (_) => (200, {'authenticated': true}),
        '/api/sync/account': (_) => (200, {'name': 'A', 'email': 'a@b.c'}),
        '/api/sync/settings': (_) => (200, <String, dynamic>{}),
        '/api/sync/status': (_) => (200, {
          'op': '',
          'phase': '',
          'last_backup_at': '2026-12-01T10:00:00Z',
          'last_backup_size': 2 * 1024 * 1024,
          'last_error': 'upload failed: googleapi: Error 403',
          'last_error_code': 'sync_drive_full',
          'last_error_op': 'backup',
          'last_error_at': '2026-12-23T10:00:00Z',
        }),
      }),
    );
    expect(find.textContaining('2.0 MB'), findsOneWidget);
    expect(
      find.textContaining(L10n.t('friendly_error_sync_drive_full')),
      findsOneWidget,
    );
    expect(find.textContaining('googleapi'), findsNothing);
    expect(find.text(L10n.t('retry')), findsOneWidget);
  });

  testWidgets('a Drive restore ends in the restart, not in a passing message',
      (tester) async {
    var running = false;
    var polls = 0;
    await pump(
      tester,
      _Backend({
        '/api/sync/auth': (_) => (200, {'authenticated': true}),
        '/api/sync/account': (_) => (200, <String, dynamic>{}),
        '/api/sync/settings': (_) => (200, <String, dynamic>{}),
        '/api/sync/pull': (_) {
          running = true;
          return (200, {'ok': 'true'});
        },
        '/api/sync/status': (_) {
          if (!running) return (200, {'op': ''});
          return ++polls < 2
              ? (200, {'op': 'restore', 'phase': 'pulling'})
              : (200, {'op': '', 'restored_at': '2026-12-23T10:00:00Z'});
        },
      }),
    );
    await tester.tap(find.text(L10n.t('backup_restore_btn_short')));
    await tester.pumpAndSettle();
    await tester.tap(find.text(L10n.t('backup_restore_confirm_btn')));
    await tester.pump();
    await tester.pump(const Duration(milliseconds: 500));
    expect(find.text(L10n.t('backup_sync_running_restore')), findsOneWidget);
    await tester.pump(const Duration(seconds: 2));
    await tester.pumpAndSettle();
    expect(find.byType(FullRestartDialog), findsOneWidget);
  });

  testWidgets('a restore asks for the restart also when the settings were closed',
      (tester) async {
    var running = false;
    var restored = '';
    final backend = _Backend({
      '/api/sync/auth': (_) => (200, {'authenticated': true}),
      '/api/sync/account': (_) => (200, <String, dynamic>{}),
      '/api/sync/settings': (_) => (200, <String, dynamic>{}),
      '/api/sync/pull': (_) {
        running = true;
        return (200, {'ok': 'true'});
      },
      '/api/sync/status': (_) =>
          (200, {'op': running ? 'restore' : '', 'restored_at': restored}),
    });
    await pump(
      tester,
      backend,
      child: Builder(
        builder: (context) => TextButton(
          onPressed: () => Navigator.of(context).push(
            MaterialPageRoute<void>(
              builder: (_) => const Scaffold(body: BackupRestoreTab()),
            ),
          ),
          child: const Icon(Icons.settings),
        ),
      ),
    );
    await tester.tap(find.byIcon(Icons.settings).first);
    await tester.pumpAndSettle();
    await tester.tap(find.text(L10n.t('backup_restore_btn_short')));
    await tester.pumpAndSettle();
    await tester.tap(find.text(L10n.t('backup_restore_confirm_btn')));
    await settle(tester);

    Navigator.of(tester.element(find.byType(BackupRestoreTab))).pop();
    await settle(tester);
    expect(find.byType(BackupRestoreTab), findsNothing);
    expect(find.byType(FullRestartDialog), findsNothing, reason: 'still running');

    running = false;
    restored = '2026-12-23T10:00:00Z';
    await tester.pump(const Duration(seconds: 2));
    await settle(tester);
    expect(find.byType(FullRestartDialog), findsOneWidget);
  });

  testWidgets('a page opened after a restore still asks for the restart', (tester) async {
    await pump(
      tester,
      _Backend({
        '/api/sync/auth': (_) => (200, {'authenticated': true}),
        '/api/sync/account': (_) => (200, <String, dynamic>{}),
        '/api/sync/settings': (_) => (200, <String, dynamic>{}),
        '/api/sync/status': (_) =>
            (200, {'op': '', 'restored_at': '2026-12-23T10:00:00Z'}),
      }),
    );
    expect(find.byType(FullRestartDialog), findsOneWidget);
  });

  testWidgets('the wipe says what goes and what stays', (tester) async {
    await pump(tester, _Backend({}));
    expect(find.text(L10n.t('backup_wipe_desc')), findsOneWidget);
    expect(find.text(L10n.t('backup_wipe_keeps')), findsOneWidget);
  });

  group('FullRestartDialog', () {
    Widget dialog(List<String> calls) => FullRestartDialog(
      title: 't',
      body: 'b',
      onFullRestart: () => calls.add('restart'),
      onReload: () => calls.add('reload'),
    );
    _Backend shutdownBackend() =>
        _Backend({'/api/shutdown': (_) => (200, {'status': 'shutting_down'})});

    testWidgets('restarts the Memo on this computer', (tester) async {
      debugDefaultTargetPlatformOverride = TargetPlatform.linux;
      final calls = <String>[];
      final backend = shutdownBackend();
      await pump(
        tester,
        backend,
        child: dialog(calls),
        prefs: {'memo_api_base_url': 'http://127.0.0.1:8090'},
      );
      await tester.tap(find.text(L10n.t('backup_restart_now')));
      await tester.pumpAndSettle();
      debugDefaultTargetPlatformOverride = null;
      expect(backend.requests.map((r) => r.path), ['/api/shutdown']);
      expect(calls, ['restart']);
    });

    testWidgets('never stops a Memo that nothing would start again', (tester) async {
      debugDefaultTargetPlatformOverride = TargetPlatform.linux;
      final calls = <String>[];
      final backend = shutdownBackend();
      await pump(
        tester,
        backend,
        child: dialog(calls),
        prefs: {'memo_api_base_url': 'http://192.168.1.20:8090'},
      );
      expect(find.text(L10n.t('backup_restart_elsewhere')), findsOneWidget);
      await tester.tap(find.byType(FilledButton));
      await tester.pumpAndSettle();
      debugDefaultTargetPlatformOverride = null;
      expect(backend.requests, isEmpty);
      expect(calls, ['reload']);
    });

    test('a browser never restarts the backend, even on the same computer', () {
      expect(
        canRestartBackend(isWeb: true, backendUrl: 'http://127.0.0.1:8090'),
        isFalse,
      );
    });
  });
}
