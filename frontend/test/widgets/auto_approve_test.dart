import 'dart:typed_data';

import 'package:dio/dio.dart';
import 'package:flutter/material.dart';
import 'package:flutter/services.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:shared_preferences/shared_preferences.dart';

import 'package:memo_flutter/core/api_client.dart';
import 'package:memo_flutter/core/l10n.dart';
import 'package:memo_flutter/providers/agent_provider.dart';
import 'package:memo_flutter/providers/auth_gate_provider.dart';
import 'package:memo_flutter/providers/chat_provider.dart';
import 'package:memo_flutter/providers/settings_provider.dart';
import 'package:memo_flutter/screens/chat_screen.dart';
import 'package:memo_flutter/widgets/chat_input.dart';

class _DownAdapter implements HttpClientAdapter {
  @override
  Future<ResponseBody> fetch(RequestOptions o, Stream<Uint8List>? r, Future<void>? c) async =>
      ResponseBody.fromString('{"error":"down"}', 503,
          headers: {Headers.contentTypeHeader: [Headers.jsonContentType]});
  @override
  void close({bool force = false}) {}
}

class _Api extends MemoApiClient {
  _Api({required this.agent, required this.auto}) : super(baseUrl: 'http://memo.test') {
    dio.httpClientAdapter = _DownAdapter();
  }
  final bool agent;
  bool auto;
  final saved = <bool>[];

  @override
  Future<bool> getAgentEnabled() async => agent;
  @override
  Future<bool> getAgentAutoPermission() async => auto;
  @override
  Future<void> setAgentAutoPermission(bool enabled) async {
    saved.add(enabled);
    auto = enabled;
  }
}

void main() {
  TestWidgetsFlutterBinding.ensureInitialized();
  late _Api api;

  Future<void> pump(WidgetTester tester, Widget body, {bool agent = true, bool auto = false}) async {
    tester.view.physicalSize = const Size(1200, 800);
    tester.view.devicePixelRatio = 1;
    addTearDown(tester.view.reset);
    SharedPreferences.setMockInitialValues({});
    final prefs = await SharedPreferences.getInstance();
    L10n.setLocale(MemoLocale.en);
    api = _Api(agent: agent, auto: auto);
    await tester.pumpWidget(ProviderScope(
      overrides: [
        prefsProvider.overrideWithValue(prefs),
        apiClientProvider.overrideWithValue(api),
        authGateProvider.overrideWith((ref) => Stream.value(const AuthGateInfo(AuthGateState.ok))),
      ],
      child: MaterialApp(home: Scaffold(body: body)),
    ));
    await tester.pumpAndSettle();
  }

  const composer = Column(
    mainAxisAlignment: MainAxisAlignment.end,
    children: [
      TextField(key: Key('elsewhere')),
      TextField(key: Key('second')),
      ChatInput(),
    ],
  );
  final box = find.descendant(of: find.byType(ChatInput), matching: find.byType(TextField));

  Future<void> shiftTab(WidgetTester tester) async {
    await tester.sendKeyDownEvent(LogicalKeyboardKey.shiftLeft);
    await tester.sendKeyEvent(LogicalKeyboardKey.tab);
    await tester.sendKeyUpEvent(LogicalKeyboardKey.shiftLeft);
    await tester.pumpAndSettle();
  }

  testWidgets('Shift+Tab in the composer asks before it stops the questions', (tester) async {
    await pump(tester, composer);
    await tester.tap(box);
    await tester.pump();
    await shiftTab(tester);
    expect(find.text(L10n.t('auto_approve_ask_title')), findsOneWidget);
    expect(api.saved, isEmpty, reason: 'nothing is switched before the answer');

    await tester.tap(find.text(L10n.t('auto_approve_keep_asking')));
    await tester.pumpAndSettle();
    expect(api.saved, isEmpty);

    await tester.tap(box);
    await tester.pump();
    await shiftTab(tester);
    await tester.tap(find.byKey(const Key('auto_approve_confirm')));
    await tester.pumpAndSettle();
    expect(api.saved, [true]);

    // Off again: at once, without a question.
    await tester.tap(box);
    await tester.pump();
    await shiftTab(tester);
    expect(find.text(L10n.t('auto_approve_ask_title')), findsNothing);
    expect(api.saved, [true, false]);
  });

  testWidgets('Shift+Tab in another field only goes to the previous one', (tester) async {
    await pump(tester, composer);
    await tester.tap(find.byKey(const Key('second')));
    await tester.pump();
    await shiftTab(tester);
    expect(find.text(L10n.t('auto_approve_ask_title')), findsNothing);
    expect(api.saved, isEmpty);
    final first = tester.widget<EditableText>(find.descendant(
        of: find.byKey(const Key('elsewhere')), matching: find.byType(EditableText)));
    expect(first.focusNode.hasFocus, isTrue);
  });

  testWidgets('where no agent answers, Shift+Tab does not touch it either', (tester) async {
    await pump(tester, composer, agent: false);
    ProviderScope.containerOf(tester.element(box)).read(agentEnabledProvider); // the shell asks for it
    await tester.pumpAndSettle();
    await tester.tap(box);
    await tester.pump();
    await shiftTab(tester);
    expect(find.text(L10n.t('auto_approve_ask_title')), findsNothing);
  });

  testWidgets('the badge in the top bar turns it off, the menu turns it on after asking', (tester) async {
    await pump(tester, const Column(children: [ChatTopBar()]), auto: true);
    await tester.tap(find.text(L10n.t('auto_permission_short')));
    await tester.pumpAndSettle();
    expect(api.saved, [false]);

    await tester.tap(find.byIcon(Icons.more_horiz));
    await tester.pumpAndSettle();
    await tester.tap(find.text(L10n.t('auto_approve_menu')));
    await tester.pumpAndSettle();
    expect(api.saved, [false]);
    await tester.tap(find.byKey(const Key('auto_approve_confirm')));
    await tester.pumpAndSettle();
    expect(api.saved, [false, true]);
    expect(find.text(L10n.t('auto_permission_short')), findsOneWidget);
  });
}
