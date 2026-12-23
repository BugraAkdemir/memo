import 'dart:async';
import 'dart:convert';
import 'dart:typed_data';

import 'package:dio/dio.dart';
import 'package:flutter/material.dart';
import 'package:flutter/services.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:shared_preferences/shared_preferences.dart';

import 'package:memo_flutter/core/api_client.dart';
import 'package:memo_flutter/core/l10n.dart';
import 'package:memo_flutter/providers/auth_gate_provider.dart';
import 'package:memo_flutter/providers/chat_provider.dart';
import 'package:memo_flutter/providers/provider_provider.dart';
import 'package:memo_flutter/providers/settings_provider.dart';
import 'package:memo_flutter/widgets/chat_input.dart';

/// Every message gets an answer that the test ends.
class _Adapter implements HttpClientAdapter {
  final sent = <String>[];
  final answers = <StreamController<Uint8List>>[];
  List<Map<String, Object?>> saved = [];

  @override
  Future<ResponseBody> fetch(RequestOptions o, Stream<Uint8List>? r, Future<void>? c) async {
    ResponseBody json(Object body, [int status = 200]) =>
        ResponseBody.fromString(jsonEncode(body), status,
            headers: {Headers.contentTypeHeader: [Headers.jsonContentType]});
    switch (o.path) {
      case '/api/chats/active':
        return json({'id': 'c1'});
      case '/api/chats/switch':
        return json({'ok': 'true'});
      case '/api/chats/stop':
        return json({'stopped': true});
      case '/api/messages':
        return json(saved);
      case '/api/chats/turn':
        return json({'running': false});
      case '/api/chats/cli-provider':
        return json({'cli_provider': ''});
      case '/api/send/stream':
        sent.add(jsonEncode(o.data));
        final answer = StreamController<Uint8List>();
        answers.add(answer);
        return ResponseBody(answer.stream, 200);
    }
    return json({'error': 'not found'}, 404);
  }

  void say(int answer, Map<String, Object?> chunk) =>
      answers[answer].add(Uint8List.fromList(utf8.encode('data: ${jsonEncode(chunk)}\n\n')));

  @override
  void close({bool force = false}) {}
}

class _Active extends ActiveProviderNotifier {
  @override
  Future<String> build() async => 'openai';
}

void main() {
  TestWidgetsFlutterBinding.ensureInitialized();

  late _Adapter adapter;
  late ProviderContainer container;

  Future<void> wait(WidgetTester tester, [int steps = 6]) async {
    for (var i = 0; i < steps; i++) {
      // Leaving a stream completes outside the test's own clock.
      await tester.runAsync(() => Future<void>.delayed(Duration.zero));
      await tester.pump(const Duration(milliseconds: 200));
    }
  }

  /// Opens the composer and asks the first question; its answer has begun.
  Future<void> ask(WidgetTester tester) async {
    SharedPreferences.setMockInitialValues({});
    final prefs = await SharedPreferences.getInstance();
    final client = MemoApiClient(baseUrl: 'http://memo.test');
    adapter = _Adapter();
    client.dio.httpClientAdapter = adapter;
    // The microphone button looks for its plugin.
    tester.binding.defaultBinaryMessenger.setMockMethodCallHandler(
        const MethodChannel('com.llfbandit.record/messages'), (_) async => null);
    container = ProviderContainer(overrides: [
      apiClientProvider.overrideWithValue(client),
      prefsProvider.overrideWithValue(prefs),
      authGateProvider.overrideWith((ref) => Stream.value(const AuthGateInfo(AuthGateState.ok))),
      activeProviderTypeProvider.overrideWith(_Active.new),
    ]);
    addTearDown(container.dispose);
    container.listen(authGateProvider, (_, _) {});
    await container.read(authGateProvider.future);
    await container.read(activeProviderTypeProvider.future);
    await tester.pumpWidget(UncontrolledProviderScope(
      container: container,
      child: const MaterialApp(
        home: Scaffold(
          body: Column(mainAxisAlignment: MainAxisAlignment.end, children: [ChatInput()]),
        ),
      ),
    ));
    await tester.pumpAndSettle();
    await tester.enterText(find.byType(TextField), 'the first question');
    await tester.tap(find.byIcon(Icons.send_rounded));
    await wait(tester);
    expect(adapter.sent.length, 1);
    adapter.say(0, {'content': 'half an answer', 'done': false});
    await wait(tester, 2);
    expect(container.read(isSendingProvider), isTrue);
  }

  /// Ends an answer, and lets the refresh that follows it happen.
  Future<void> finish(WidgetTester tester, int answer) async {
    adapter.say(answer, {'content': '', 'done': true, 'finish_reason': 'stop'});
    unawaited(adapter.answers[answer].close());
    await wait(tester);
  }

  String text(WidgetTester tester) =>
      tester.widget<TextField>(find.byType(TextField)).controller!.text;

  /// testWidgets that lets go of the providers inside the test: Flutter before
  /// 3.50 looks for waiting timers before the tear-downs run.
  void testInput(String name, Future<void> Function(WidgetTester tester) body) =>
      testWidgets(name, (tester) async {
        await body(tester);
        await tester.pumpWidget(const SizedBox());
        container.dispose();
      });

  testInput('Enter while Memo answers lets the message wait, and then it goes', (tester) async {
    await ask(tester);
    expect(find.byKey(const Key('queue_message')), findsNothing);
    await tester.enterText(find.byType(TextField), 'and another thing');
    await tester.pump();
    expect(find.byKey(const Key('queue_message')), findsOneWidget, reason: 'for phones');
    await tester.sendKeyEvent(LogicalKeyboardKey.enter);
    await wait(tester);
    expect(text(tester), isEmpty);
    expect(find.text(L10n.t('queued_label')), findsOneWidget);
    expect(find.text('and another thing'), findsOneWidget);
    expect(adapter.sent.length, 1, reason: 'it waits');

    await finish(tester, 0);
    expect(adapter.sent.length, 2);
    expect(adapter.sent.last, contains('and another thing'));
    expect(find.text(L10n.t('queued_label')), findsNothing);
    await finish(tester, 1);
    await tester.pump(const Duration(seconds: 3));
    expect(adapter.sent.length, 2);
  });

  testInput('a waiting message can be taken back', (tester) async {
    await ask(tester);
    await tester.enterText(find.byType(TextField), 'never mind');
    await tester.pump();
    await tester.tap(find.byKey(const Key('queue_message')));
    await tester.pump();
    await tester.enterText(find.byType(TextField), 'something new');
    await tester.tap(find.byTooltip(L10n.t('queued_cancel')));
    await tester.pump();
    expect(text(tester), 'never mind\n\nsomething new');
    await finish(tester, 0);
    await tester.pump(const Duration(seconds: 3));
    expect(adapter.sent.length, 1);
  });

  testInput('after stop the waiting message is back in the box, not sent', (tester) async {
    await ask(tester);
    await tester.enterText(find.byType(TextField), 'wait for me');
    await tester.pump();
    await tester.tap(find.byKey(const Key('queue_message')));
    await tester.pump();
    adapter.saved = [
      {'role': 'user', 'content': 'the first question', 'timestamp': '10:00'},
      {'role': 'assistant', 'content': 'half an answer', 'timestamp': '10:00'},
    ];
    await tester.tap(find.byIcon(Icons.stop_rounded));
    await tester.pump();
    expect(text(tester), 'wait for me');
    unawaited(adapter.answers[0].close());
    await wait(tester, 20);
    expect(adapter.sent.length, 1);
    expect(text(tester), 'wait for me');
  });

  testInput('after an error the waiting message is not sent into it', (tester) async {
    await ask(tester);
    await tester.enterText(find.byType(TextField), 'wait for me');
    await tester.pump();
    await tester.tap(find.byKey(const Key('queue_message')));
    await tester.pump();
    adapter.saved = [
      {'role': 'user', 'content': 'the first question', 'timestamp': '10:00'},
      {'role': 'assistant', 'content': '⚠️ failed', 'timestamp': '10:00'},
    ];
    adapter.say(0, {'error': '⚠️ the provider failed', 'done': true});
    unawaited(adapter.answers[0].close());
    await wait(tester, 20);
    expect(adapter.sent.length, 1);
    expect(text(tester), 'wait for me');
    expect(find.text(L10n.t('queued_label')), findsNothing);
  });

  testInput('a waiting message stays with its chat', (tester) async {
    await ask(tester);
    await tester.enterText(find.byType(TextField), 'for the first chat');
    await tester.pump();
    await tester.tap(find.byKey(const Key('queue_message')));
    await tester.pump();
    unawaited(container.read(activeChatIdProvider.notifier).switchTo('c2'));
    await wait(tester);
    expect(find.text(L10n.t('queued_label')), findsNothing);
    expect(adapter.sent.length, 1, reason: 'never into the other chat');

    unawaited(container.read(activeChatIdProvider.notifier).switchTo('c1'));
    await wait(tester);
    expect(adapter.sent.length, 2);
    expect(adapter.sent.last, contains('for the first chat'));
    unawaited(adapter.answers[0].close());
    await finish(tester, 1);
    await tester.pump(const Duration(seconds: 3));
  });
}
