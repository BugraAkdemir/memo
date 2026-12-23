import 'dart:convert';
import 'dart:typed_data';

import 'package:dio/dio.dart';
import 'package:flutter/material.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:flutter_test/flutter_test.dart';

import 'package:memo_flutter/core/api_client.dart';
import 'package:memo_flutter/core/l10n.dart';
import 'package:memo_flutter/models/chat.dart';
import 'package:memo_flutter/providers/auth_gate_provider.dart';
import 'package:memo_flutter/providers/chat_provider.dart';
import 'package:memo_flutter/providers/tasklist_provider.dart';
import 'package:memo_flutter/screens/tasks_screen.dart';

/// Serves the task lists in [lists]; a create fails while [refuse] is set.
class _TasksAdapter implements HttpClientAdapter {
  _TasksAdapter([this.lists = const []]);
  List<Map<String, Object?>> lists;
  String? refuse;
  final posts = <(String, Object?)>[];

  @override
  Future<ResponseBody> fetch(
    RequestOptions o,
    Stream<Uint8List>? requestStream,
    Future<void>? cancelFuture,
  ) async {
    Object body = lists;
    var code = 200;
    if (o.method == 'POST') {
      posts.add((o.path, o.data));
      if (refuse != null) {
        code = 500;
        body = {'error': refuse};
      } else {
        body = {'id': 'new', 'chat_id': 'c1', 'title': 'x'};
      }
    }
    return ResponseBody.fromString(jsonEncode(body), code, headers: {
      Headers.contentTypeHeader: [Headers.jsonContentType],
    });
  }

  @override
  void close({bool force = false}) {}
}

class _Chats extends ChatListNotifier {
  @override
  Future<List<ChatSession>> build() async => const [
        ChatSession(
          id: 'c1',
          title: 'Site',
          createdAt: '',
          updatedAt: '',
          msgCount: 1,
          projectPath: '/work/site',
        ),
      ];
}

class _Lists extends TaskListsNotifier {
  // A periodic timer would defeat pumpAndSettle.
  @override
  void startPolling() {}
}

Map<String, Object?> _list(String id, String status,
        {String chat = 'c1', int stuck = 0, String note = ''}) =>
    {
      'id': id,
      'title': 'List $id',
      'status': status,
      'chat_id': chat,
      'item_count': 3,
      'done_count': 1,
      'stuck_count': stuck,
      'note': note,
    };

Future<void> _pump(WidgetTester tester, _TasksAdapter adapter) async {
  tester.view.physicalSize = const Size(360, 700);
  tester.view.devicePixelRatio = 1;
  addTearDown(tester.view.reset);
  final client = MemoApiClient(baseUrl: 'http://memo.test');
  client.dio.httpClientAdapter = adapter;
  final container = ProviderContainer(overrides: [
    apiClientProvider.overrideWithValue(client),
    chatListProvider.overrideWith(_Chats.new),
    taskListsProvider.overrideWith(_Lists.new),
    authGateProvider.overrideWith(
      (ref) => Stream.value(const AuthGateInfo(AuthGateState.ok)),
    ),
  ]);
  addTearDown(container.dispose);
  await container.read(authGateProvider.future);
  await tester.pumpWidget(UncontrolledProviderScope(
    container: container,
    child: const MaterialApp(home: TasksScreen(initialChatId: 'c1')),
  ));
  await tester.pumpAndSettle();
}

void main() {
  setUp(() => L10n.setLocale(MemoLocale.tr));
  tearDown(() => L10n.setLocale(MemoLocale.en));

  Future<void> openForm(WidgetTester tester) async {
    await tester.tap(find.text(L10n.t('taskloop_new_list')));
    await tester.pumpAndSettle();
  }

  testWidgets('every card says how its list is doing and has the fitting next step', (tester) async {
    await _pump(tester, _TasksAdapter([
      _list('a', 'failed', chat: 'c2', stuck: 1, note: 'plan yok'),
      _list('b', 'awaiting-plan-approval', chat: 'c3'),
      _list('c', 'done', chat: 'c4'),
    ]));
    expect(tester.takeException(), isNull);
    expect(find.textContaining(L10n.t('task_status_failed')), findsOneWidget);
    expect(find.text(L10n.t('task_reason', {'e': 'plan yok'})), findsOneWidget);
    expect(find.byTooltip(L10n.t('task_retry_failed')), findsOneWidget);
    expect(find.textContaining(L10n.t('task_phase_awaiting_plan')), findsOneWidget);
    expect(find.byTooltip(L10n.t('task_card_view_approve_plan')), findsOneWidget);
    expect(find.textContaining(L10n.t('taskloop_done')), findsOneWidget);
  });

  // Any running list used to block every other one.
  testWidgets('a running list blocks only the lists of its own chat', (tester) async {
    await _pump(tester, _TasksAdapter([
      _list('a', 'executing'),
      _list('b', 'idle'),
      _list('c', 'idle', chat: 'c2'),
    ]));
    expect(find.byTooltip(L10n.t('taskloop_another_running')), findsOneWidget);
    expect(find.byTooltip(L10n.t('start')), findsOneWidget);
  });

  testWidgets('starting names the folder and what runs without asking', (tester) async {
    final adapter = _TasksAdapter([_list('a', 'idle')]);
    await _pump(tester, adapter);
    await tester.tap(find.byTooltip(L10n.t('start')));
    await tester.pumpAndSettle();
    expect(find.textContaining('/work/site'), findsOneWidget);
    expect(adapter.posts, isEmpty);
    await tester.tap(find.widgetWithText(FilledButton, L10n.t('start')));
    await tester.pumpAndSettle();
    expect(adapter.posts.single.$1, '/api/tasklists/a/start');
  });

  testWidgets('the form asks for an item instead of doing nothing, and scrolls on a phone', (tester) async {
    final adapter = _TasksAdapter();
    await _pump(tester, adapter);
    await openForm(tester);
    expect(tester.takeException(), isNull);

    await tester.tap(find.text(L10n.t('save')));
    await tester.pumpAndSettle();
    expect(find.text(L10n.t('tasklist_item_required')), findsOneWidget);
    expect(adapter.posts, isEmpty);

    // Without a title the first item names the list.
    await tester.enterText(find.byKey(const ValueKey('list-item-0')), 'sayfayı yap');
    await tester.tap(find.text(L10n.t('save')));
    await tester.pumpAndSettle();
    expect(find.byType(AlertDialog), findsNothing);
    final (path, data) = adapter.posts.single;
    expect(path, '/api/tasklists');
    expect((data as Map)['title'], 'sayfayı yap');
    expect(data['items'], ['sayfayı yap']);
  });

  testWidgets('a refused list keeps the form open with the reason and what was typed', (tester) async {
    final adapter = _TasksAdapter()..refuse = 'dosya yok';
    await _pump(tester, adapter);
    await openForm(tester);
    await tester.enterText(find.byKey(const ValueKey('list-item-0')), 'sayfayı yap');
    await tester.tap(find.text(L10n.t('save')));
    await tester.pumpAndSettle();
    expect(find.text('dosya yok'), findsOneWidget);
    expect(find.text('sayfayı yap'), findsOneWidget);
  });

  testWidgets('save and start asks for the consent before anything runs', (tester) async {
    final adapter = _TasksAdapter();
    await _pump(tester, adapter);
    await openForm(tester);
    await tester.enterText(find.byKey(const ValueKey('list-item-0')), 'sayfayı yap');
    await tester.tap(find.text(L10n.t('tasklist_save_start')));
    await tester.pumpAndSettle();
    expect(find.textContaining('/work/site'), findsOneWidget);
    expect(adapter.posts.map((p) => p.$1), ['/api/tasklists']);
  });
}
