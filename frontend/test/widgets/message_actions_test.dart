import 'package:flutter/gestures.dart';
import 'package:flutter/material.dart';
import 'package:flutter/services.dart';
import 'package:flutter_test/flutter_test.dart';

import 'package:memo_flutter/core/l10n.dart';
import 'package:memo_flutter/models/chat.dart';
import 'package:memo_flutter/widgets/chat_message_list.dart';
import 'package:memo_flutter/widgets/message_actions.dart';

const _messages = [
  ChatMessage(role: 'user', content: 'What is the capital?', timestamp: '10:00'),
  ChatMessage(
    role: 'assistant',
    content: 'Ankara',
    timestamp: '10:01',
    tokens: 12,
    durationSecs: 1.5,
  ),
  ChatMessage(role: 'user', content: 'And of France?', timestamp: '10:02'),
  ChatMessage(role: 'assistant', content: 'Paris', timestamp: '10:03', memoryUsed: 2),
];

void main() {
  late List<String> calls;

  setUp(() => calls = []);

  Future<void> pump(
    WidgetTester tester, {
    TargetPlatform platform = TargetPlatform.linux,
    bool typing = false,
    bool canAsk = true,
  }) async {
    tester.view.physicalSize = const Size(900, 900);
    tester.view.devicePixelRatio = 1;
    addTearDown(tester.view.reset);
    await tester.pumpWidget(MaterialApp(
      theme: ThemeData(platform: platform),
      home: Scaffold(
        body: ChatMessageList(
          apiBaseUrl: 'http://memo.test',
          messages: _messages,
          isTyping: typing,
          onEdit: (i, text) => calls.add('save $i $text'),
          onDelete: (i) => calls.add('delete $i'),
          onAskAgain: canAsk ? (i) => calls.add('again $i') : null,
          onEditAndSend: canAsk ? (i, text) => calls.add('send $i $text') : null,
          onShowMemories: (i) => calls.add('memories $i'),
          onRemember: (text) => calls.add('remember $text'),
        ),
      ),
    ));
    await tester.pump(const Duration(milliseconds: 400));
  }

  double opacityOf(WidgetTester tester, Finder button) => tester
      .widget<Opacity>(find.ancestor(of: button, matching: find.byType(Opacity)).first)
      .opacity;

  testWidgets('with a mouse the row shows on the last answer and under the pointer', (tester) async {
    await pump(tester);
    final copies = find.byKey(const Key('message_copy'));
    expect(copies, findsNWidgets(2));
    expect(opacityOf(tester, copies.first), 0);
    expect(opacityOf(tester, copies.last), 1);
    expect(find.byKey(const Key('message_ask_again')), findsOneWidget);

    final before = tester.getRect(find.text('Paris'));
    final mouse = await tester.createGesture(kind: PointerDeviceKind.mouse);
    await mouse.addPointer(location: Offset.zero);
    addTearDown(mouse.removePointer);
    await mouse.moveTo(tester.getCenter(find.text('Ankara')));
    await tester.pump();
    expect(opacityOf(tester, copies.first), 1);
    expect(tester.getRect(find.text('Paris')), before, reason: 'nothing moves');
  });

  testWidgets('the keyboard reaches the row and shows it', (tester) async {
    await pump(tester);
    final first = find.byKey(const Key('message_copy')).first;
    Focus.of(tester.element(find.descendant(of: first, matching: find.byIcon(Icons.copy))))
        .requestFocus();
    await tester.pump();
    await tester.pump();
    expect(opacityOf(tester, first), 1);
  });

  testWidgets('on a phone every message has its actions, and copy works', (tester) async {
    String? copied;
    tester.binding.defaultBinaryMessenger.setMockMethodCallHandler(SystemChannels.platform,
        (call) async {
      if (call.method == 'Clipboard.setData') copied = (call.arguments as Map)['text'] as String;
      return null;
    });
    addTearDown(() => tester.binding.defaultBinaryMessenger
        .setMockMethodCallHandler(SystemChannels.platform, null));
    await pump(tester, platform: TargetPlatform.android);
    final copy = find.byKey(const Key('message_copy')).first;
    expect(opacityOf(tester, copy), 1);
    expect(tester.getSize(copy).height, greaterThanOrEqualTo(36));
    await tester.tap(copy);
    await tester.pump();
    expect(copied, 'Ankara');

    // One's own message: through its menu.
    await tester.tap(find.byKey(const Key('message_more')).first);
    await tester.pump(const Duration(milliseconds: 400));
    await tester.tap(find.text(L10n.t('copy')));
    await tester.pump(const Duration(milliseconds: 400));
    expect(copied, 'What is the capital?');
  });

  testWidgets('try again is on the last answer, and only when the chat is idle', (tester) async {
    await pump(tester);
    await tester.tap(find.byKey(const Key('message_ask_again')));
    expect(calls, ['again 3']);
    await pump(tester, typing: true);
    expect(find.byKey(const Key('message_ask_again')), findsNothing);
    await pump(tester, canAsk: false);
    expect(find.byKey(const Key('message_ask_again')), findsNothing);
  });

  Future<void> openEdit(WidgetTester tester, int message) async {
    await tester.tap(find.byKey(const Key('message_more')).at(message));
    await tester.pump(const Duration(milliseconds: 400));
    await tester.tap(find.text(L10n.t('edit')));
    await tester.pump(const Duration(milliseconds: 400));
    expect(find.byType(EditMessageDialog), findsOneWidget);
  }

  testWidgets('editing a question asks it again and says what goes', (tester) async {
    await pump(tester, platform: TargetPlatform.android);
    await openEdit(tester, 0);
    expect(find.text(L10n.t('edit_message_removes', {'n': '3'})), findsOneWidget);
    await tester.enterText(find.byType(TextField), 'What is the capital of Turkey?');
    await tester.tap(find.text(L10n.t('edit_message_send')));
    await tester.pump(const Duration(milliseconds: 400));
    expect(calls, ['send 0 What is the capital of Turkey?']);

    await openEdit(tester, 0);
    await tester.tap(find.text(L10n.t('edit_message_only_save')));
    await tester.pump(const Duration(milliseconds: 400));
    expect(calls.last, 'save 0 What is the capital?');
  });

  testWidgets('memories used and "Remember this" are one tap away', (tester) async {
    await pump(tester, platform: TargetPlatform.android);
    await tester.tap(find.byKey(const Key('message_memories')));
    expect(calls, ['memories 3']);
    await tester.tap(find.byKey(const Key('message_more')).at(1));
    await tester.pump(const Duration(milliseconds: 400));
    await tester.tap(find.text(L10n.t('remember_this')));
    await tester.pump(const Duration(milliseconds: 400));
    expect(calls.last, 'remember Ankara');
  });

  testWidgets('an answer can only be saved, and its menu shows its figures', (tester) async {
    await pump(tester, platform: TargetPlatform.android);
    await tester.tap(find.byKey(const Key('message_more')).at(1));
    await tester.pump(const Duration(milliseconds: 400));
    expect(
      find.text('${L10n.t('msg_stats_tokens', {'n': '12'})} · ${L10n.t('msg_stats_duration', {'s': '1.5'})}'),
      findsOneWidget,
    );
    await tester.tap(find.text(L10n.t('edit')));
    await tester.pump(const Duration(milliseconds: 400));
    expect(find.text(L10n.t('edit_message_send')), findsNothing);
    await tester.tap(find.text(L10n.t('save')));
    await tester.pump(const Duration(milliseconds: 400));
    expect(calls, ['save 1 Ankara']);
  });
}
