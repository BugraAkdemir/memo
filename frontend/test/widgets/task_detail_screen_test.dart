import 'dart:convert';
import 'dart:typed_data';

import 'package:dio/dio.dart';
import 'package:flutter/material.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:flutter_test/flutter_test.dart';

import 'package:memo_flutter/core/api_client.dart';
import 'package:memo_flutter/core/l10n.dart';
import 'package:memo_flutter/models/chat.dart';
import 'package:memo_flutter/models/task_list.dart';
import 'package:memo_flutter/providers/auth_gate_provider.dart';
import 'package:memo_flutter/providers/chat_provider.dart'
    show ChatListNotifier, apiClientProvider, chatListProvider;
import 'package:memo_flutter/providers/tasklist_provider.dart';
import 'package:memo_flutter/screens/task_detail_screen.dart';

class _FakeRunningTasks extends RunningTasksNotifier {
  _FakeRunningTasks(this._data);
  final List<RunningTaskInfo> _data;
  int builds = 0;

  @override
  Future<List<RunningTaskInfo>> build() async {
    builds++;
    return _data;
  }

  /// The next poll finds nothing running.
  void finish() => state = AsyncData(<RunningTaskInfo>[]);

  // No real polling in tests (a periodic Timer would defeat pumpAndSettle).
  @override
  void startPolling() {}
  @override
  void stopPolling() {}
}

/// Serves one saved task list; [status], [items] and [note] can change between
/// polls. Records the control calls it gets.
class _ListAdapter implements HttpClientAdapter {
  _ListAdapter({required this.status, this.mode = '', this.items = const [], this.note = ''});
  String status;
  String mode;
  String note;
  List<Map<String, Object?>> items;
  bool planFails = false;
  bool refuses = false;
  final posts = <String>[];

  @override
  Future<ResponseBody> fetch(
    RequestOptions options,
    Stream<Uint8List>? requestStream,
    Future<void>? cancelFuture,
  ) async {
    Object body = const {};
    var code = 200;
    if (options.method == 'POST') {
      posts.add(options.path);
      if (refuses) {
        code = 500;
        body = {'error': 'database is locked'};
      }
    } else if (options.path.endsWith('/plan')) {
      if (planFails) {
        code = 500;
        body = {'error': 'plan is gone'};
      } else {
        body = {'plan_md': '# the plan'};
      }
    } else {
      body = {
        'id': 'L1',
        'chat_id': 'c1',
        'title': 'Ship feature',
        'status': status,
        'mode': mode,
        'note': note,
        'items': items,
      };
    }
    return ResponseBody.fromString(jsonEncode(body), code, headers: {
      Headers.contentTypeHeader: [Headers.jsonContentType],
    });
  }

  @override
  void close({bool force = false}) {}
}

Future<ProviderContainer> _pumpList(
  WidgetTester tester,
  HttpClientAdapter adapter, {
  List<RunningTaskInfo> running = const [],
}) async {
  tester.view.physicalSize = const Size(360, 1400);
  tester.view.devicePixelRatio = 1;
  addTearDown(tester.view.reset);
  final client = MemoApiClient(baseUrl: 'http://memo.test');
  client.dio.httpClientAdapter = adapter;
  final container = ProviderContainer(overrides: [
    apiClientProvider.overrideWithValue(client),
    runningTasksProvider.overrideWith(() => _FakeRunningTasks(running)),
    chatListProvider.overrideWith(_NoChats.new),
    authGateProvider.overrideWith(
      (ref) => Stream.value(const AuthGateInfo(AuthGateState.ok)),
    ),
  ]);
  addTearDown(container.dispose);
  await container.read(authGateProvider.future);
  await tester.pumpWidget(UncontrolledProviderScope(
    container: container,
    child: const MaterialApp(
      home: TaskDetailScreen(taskListId: 'L1', title: 'Ship feature'),
    ),
  ));
  await _frames(tester);
  return container;
}

class _NoChats extends ChatListNotifier {
  @override
  Future<List<ChatSession>> build() async => const [];
}

/// A few frames: requests and the rebuilds they cause. pumpAndSettle would wait
/// for spinners that turn for as long as a list runs.
Future<void> _frames(WidgetTester tester) async {
  for (var i = 0; i < 8; i++) {
    await tester.pump(const Duration(milliseconds: 50));
  }
}

void main() {
  testWidgets('TaskDetailScreen shows phase, progress and sub-agent chips', (tester) async {
    final info = const RunningTaskInfo(
      id: 'L1',
      title: 'Ship feature',
      phase: 'executing',
      doneCount: 1,
      itemCount: 3,
      currentItem: 'wire the endpoint',
      elapsedSec: 42,
      subAgents: ['coder', 'reviewer'],
    );

    await _pumpList(tester, _ListAdapter(status: 'executing'), running: [info]);

    expect(find.text('Ship feature'), findsWidgets);
    expect(find.textContaining(L10n.t('task_phase_executing')), findsOneWidget);
    // BUG-PLAN11(b): was a bare, unlabeled '1/3' — now carries the same
    // 'madde'/'item' label the chat activity block's progress line uses.
    expect(find.text('${L10n.t('task_card_item')} 1/3'), findsOneWidget);
    expect(find.text('wire the endpoint'), findsOneWidget);
    expect(find.text('coder'), findsOneWidget);
    expect(find.text('reviewer'), findsOneWidget);
    expect(find.byType(LinearProgressIndicator), findsOneWidget);

    // A running task shows Pause (not Resume — resuming an already-running
    // task is a no-op and used to 500).
    expect(find.text(L10n.t('task_pause')), findsOneWidget);
    expect(find.text(L10n.t('task_resume')), findsNothing);
    expect(find.text(L10n.t('task_cancel')), findsOneWidget);
    expect(find.text(L10n.t('task_skip')), findsOneWidget);
  });

  testWidgets('an instruction that could not be delivered stays in the field', (tester) async {
    final adapter = _ListAdapter(status: 'executing')..refuses = true;
    await _pumpList(tester, adapter, running: const [
      RunningTaskInfo(id: 'L1', title: 'Ship feature', phase: 'executing', itemCount: 3),
    ]);
    await tester.enterText(find.byType(TextField), 'Write the tests first');
    await tester.tap(find.byTooltip(L10n.t('task_inject_send')));
    await _frames(tester);
    expect(adapter.posts, ['/api/tasks/L1/inject']);
    expect(find.text('Write the tests first'), findsOneWidget);

    adapter.refuses = false;
    await tester.tap(find.byTooltip(L10n.t('task_inject_send')));
    await _frames(tester);
    expect(adapter.posts.length, 2);
    expect(find.text('Write the tests first'), findsNothing);
  });

  // After a run the screen used to say "Paused" whatever had happened, with
  // Resume, Skip and Cancel for every state.
  testWidgets('a list that ended with failures says which items and why, and offers to retry them', (tester) async {
    final adapter = _ListAdapter(status: 'done', items: [
      {'id': 'i1', 'text': 'build page', 'status': 'done', 'result': 'wrote index.html'},
      {'id': 'i2', 'text': 'add search', 'status': 'stuck', 'note': 'the test failed', 'rounds': 2},
    ]);
    await _pumpList(tester, adapter);

    expect(find.textContaining(L10n.t('task_status_partly')), findsOneWidget);
    expect(find.text(L10n.t('task_hint_partly', {'n': '1'})), findsOneWidget);
    expect(find.text('wrote index.html'), findsOneWidget);
    expect(find.text(L10n.t('task_reason', {'e': 'the test failed'})), findsOneWidget);
    expect(find.text(L10n.t('task_item_rounds', {'n': '2'})), findsOneWidget);
    for (final key in ['task_resume', 'task_skip', 'task_cancel', 'task_pause']) {
      expect(find.text(L10n.t(key)), findsNothing, reason: '$key does nothing for a list that ended');
    }

    await tester.tap(find.text(L10n.t('task_retry_failed')));
    await _frames(tester);
    expect(adapter.posts, ['/api/tasks/L1/retry']);
  });

  testWidgets('a list that failed before its first item shows the reason and can be started again', (tester) async {
    await _pumpList(
      tester,
      _ListAdapter(status: 'failed', note: 'the plan could not be made', items: [
        {'id': 'i1', 'text': 'build page', 'status': 'pending'},
      ]),
    );
    expect(find.text(L10n.t('task_reason', {'e': 'the plan could not be made'})), findsOneWidget);
    expect(find.text(L10n.t('task_start_again')), findsOneWidget);
  });

  testWidgets('cancelling asks first, and says that it is for good', (tester) async {
    final adapter = _ListAdapter(status: 'paused');
    await _pumpList(tester, adapter);
    expect(find.text(L10n.t('task_resume')), findsOneWidget);

    await tester.tap(find.text(L10n.t('task_cancel')));
    await _frames(tester);
    expect(find.text(L10n.t('task_cancel_body')), findsOneWidget);
    await tester.tap(find.text(L10n.t('task_cancel_no')));
    await _frames(tester);
    expect(adapter.posts, isEmpty);

    await tester.tap(find.text(L10n.t('task_cancel')));
    await _frames(tester);
    await tester.tap(find.text(L10n.t('task_cancel_yes')));
    await _frames(tester);
    expect(adapter.posts, ['/api/tasks/L1/cancel']);
  });

  testWidgets('a planned list has no Skip: its steps depend on each other', (tester) async {
    await _pumpList(
      tester,
      _ListAdapter(status: 'executing', mode: 'planlayıcı'),
      running: const [RunningTaskInfo(id: 'L1', phase: 'executing', mode: 'planlayıcı', itemCount: 1)],
    );
    expect(find.text(L10n.t('task_pause')), findsOneWidget);
    expect(find.text(L10n.t('task_skip')), findsNothing);
  });

  // The plan used to be asked for only when the screen was opened.
  testWidgets('a plan that gets ready while the screen is open appears by itself', (tester) async {
    final adapter = _ListAdapter(status: 'planning', mode: 'planlayıcı');
    final container = await _pumpList(
      tester,
      adapter,
      running: const [RunningTaskInfo(id: 'L1', phase: 'planning', mode: 'planlayıcı', itemCount: 1)],
    );
    expect(find.text(L10n.t('taskdetail_plan_approve')), findsNothing);

    adapter.status = 'awaiting-plan-approval';
    final running = container.read(runningTasksProvider.notifier) as _FakeRunningTasks;
    running.finish();
    await _frames(tester);
    expect(find.text('# the plan'), findsOneWidget);
    expect(find.text(L10n.t('taskdetail_plan_approve')), findsOneWidget);
    expect(find.text(L10n.t('task_resume')), findsNothing);

    // What the person changed in it survives the next poll.
    await tester.enterText(find.text('# the plan'), '# my plan');
    running.finish();
    await _frames(tester);
    expect(find.text('# my plan'), findsOneWidget);

    // Approving shows the new state at once and leaves the polling alone: a
    // provider that is built again stops it, and the page would stand still.
    adapter.status = 'executing';
    await tester.tap(find.text(L10n.t('taskdetail_plan_approve')));
    await _frames(tester);
    expect(adapter.posts, ['/api/tasklists/L1/approve-plan']);
    expect(find.text(L10n.t('task_pause')), findsOneWidget);
    expect(running.builds, 1);
  });

  testWidgets('a plan that cannot be loaded says so and can be tried again', (tester) async {
    final adapter = _ListAdapter(status: 'awaiting-plan-approval')..planFails = true;
    await _pumpList(tester, adapter);
    expect(find.text('plan is gone'), findsOneWidget);
    expect(find.text(L10n.t('taskdetail_plan_approve')), findsNothing);

    adapter.planFails = false;
    await tester.tap(find.text(L10n.t('retry')));
    await _frames(tester);
    expect(find.text(L10n.t('taskdetail_plan_approve')), findsOneWidget);
  });

  // O11 regression: _approve's catch block showed the raw exception via
  // Text('$e') instead of routing it through FriendlyError.describeGeneric
  // like every other error surface in the app — a user staring at an
  // untranslated DioException dump ("DioException [bad response]: ...")
  // instead of a short, plain-language message.
  testWidgets('a failed plan approval shows the friendly generic message, not a raw exception', (tester) async {
    // The auth gate must have spoken before the screen loads anything (M5,
    // stability audit); _pumpList resolves it first.
    await _pumpList(tester, _FakeApprovalFailsAdapter());

    final approveButton = find.text(L10n.t('taskdetail_plan_approve'));
    expect(approveButton, findsOneWidget,
        reason: 'an awaiting-plan-approval task must show the approve button');

    await tester.tap(approveButton);
    await _frames(tester);

    expect(find.textContaining('DioException'), findsNothing,
        reason: 'must not leak a raw Dio exception dump into the SnackBar');
    // describeGeneric extracts the backend's own {"error": "..."} message
    // cleanly for a bad-response failure — this is the exact text it
    // produces for this scenario, not a fabricated expectation.
    expect(find.textContaining('approve failed'), findsOneWidget,
        reason: 'must show FriendlyError.describeGeneric\'s extracted message instead');
  });
}

/// Answers getTaskList/getTaskPlanMd successfully (status
/// "awaiting-plan-approval", a trivial plan) and saveTaskPlanMd
/// successfully, but fails the approve-plan POST with a 500 — for the O11
/// regression test above.
class _FakeApprovalFailsAdapter implements HttpClientAdapter {
  @override
  Future<ResponseBody> fetch(
    RequestOptions options,
    Stream<Uint8List>? requestStream,
    Future<void>? cancelFuture,
  ) async {
    if (options.path.endsWith('/approve-plan')) {
      return ResponseBody.fromString('{"error":"approve failed"}', 500, headers: {
        Headers.contentTypeHeader: [Headers.jsonContentType],
      });
    }
    if (options.path.endsWith('/plan') && options.method == 'GET') {
      return ResponseBody.fromString('{"plan_md":"# Plan\\n- S1"}', 200, headers: {
        Headers.contentTypeHeader: [Headers.jsonContentType],
      });
    }
    if (options.path.endsWith('/plan')) {
      // saveTaskPlanMd (PUT) — succeed with an empty body.
      return ResponseBody.fromString('{}', 200, headers: {
        Headers.contentTypeHeader: [Headers.jsonContentType],
      });
    }
    // getTaskList
    return ResponseBody.fromString(
      '{"id":"L1","status":"awaiting-plan-approval","items":[]}',
      200,
      headers: {
        Headers.contentTypeHeader: [Headers.jsonContentType],
      },
    );
  }

  @override
  void close({bool force = false}) {}
}
