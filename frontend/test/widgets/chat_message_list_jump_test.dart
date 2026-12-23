import 'package:flutter/material.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:memo_flutter/core/l10n.dart';
import 'package:memo_flutter/models/chat.dart';
import 'package:memo_flutter/widgets/chat_message_list.dart';

List<ChatMessage> messages(int count) => List.generate(
  count,
  (i) => ChatMessage(role: 'user', content: 'Message $i', timestamp: '$i'),
);

Widget chat(
  List<ChatMessage> items, {
  String chatId = 'c1',
  String streaming = '',
}) => MaterialApp(
  home: Scaffold(
    body: ChatMessageList(
      messages: items,
      apiBaseUrl: 'http://localhost:8090',
      chatId: chatId,
      streamingContent: streaming,
    ),
  ),
);

ScrollController controllerOf(WidgetTester tester) =>
    tester.widget<ListView>(find.byType(ListView)).controller!;

void main() {
  testWidgets('a chat opens at its end, and so does the next one', (tester) async {
    await tester.pumpWidget(chat(messages(60)));
    await tester.pumpAndSettle();
    expect(controllerOf(tester).position.extentAfter, lessThan(1));
    expect(find.text('Message 59'), findsOneWidget);

    await tester.drag(find.byType(ListView), const Offset(0, 900));
    await tester.pumpAndSettle();
    expect(find.text('Message 59'), findsNothing);
    await tester.pumpWidget(chat(messages(60), chatId: 'c2'));
    await tester.pumpAndSettle();
    expect(controllerOf(tester).position.extentAfter, lessThan(1));
    expect(tester.takeException(), isNull);
  });

  testWidgets('your own message is shown wherever you had scrolled to', (tester) async {
    await tester.pumpWidget(chat(messages(40)));
    await tester.pumpAndSettle();
    await tester.drag(find.byType(ListView), const Offset(0, 600));
    await tester.pumpAndSettle();
    await tester.pumpWidget(chat([
      ...messages(40),
      const ChatMessage(role: 'user', content: 'My question', timestamp: '40'),
    ]));
    await tester.pumpAndSettle();
    expect(find.text('My question'), findsOneWidget);
    expect(controllerOf(tester).position.extentAfter, lessThan(1));
  });

  testWidgets('the view follows an answer until you scroll up', (tester) async {
    String answer(int lines) => List.generate(lines, (i) => 'line $i').join('\n\n');
    await tester.pumpWidget(chat(messages(20)));
    await tester.pumpAndSettle();
    // Up and back to the end: from there it goes along again.
    await tester.drag(find.byType(ListView), const Offset(0, 200));
    await tester.pumpAndSettle();
    await tester.drag(find.byType(ListView), const Offset(0, -400));
    await tester.pumpAndSettle();
    await tester.pumpWidget(chat(messages(20), streaming: answer(3)));
    await tester.pumpAndSettle();
    // A big piece at once: more than the old "close to the end" limit.
    await tester.pumpWidget(chat(messages(20), streaming: answer(30)));
    await tester.pumpAndSettle();
    expect(controllerOf(tester).position.extentAfter, lessThan(1));

    // A small step up is enough to stay there.
    await tester.drag(find.byType(ListView), const Offset(0, 45));
    await tester.pumpAndSettle();
    final offset = controllerOf(tester).offset;
    await tester.pumpWidget(chat(messages(20), streaming: answer(60)));
    await tester.pumpAndSettle();
    expect(controllerOf(tester).offset, closeTo(offset, 1));
    expect(tester.takeException(), isNull);
  });

  testWidgets('one click returns to the latest message after scrolling up', (
    tester,
  ) async {
    await tester.pumpWidget(chat(messages(40)));
    await tester.pumpAndSettle();
    final list = find.byType(ListView);
    final controller = tester.widget<ListView>(list).controller!;
    controller.jumpTo(controller.position.maxScrollExtent);
    await tester.pumpAndSettle();
    final jump = find.byTooltip(L10n.t('chat_jump_to_latest'));
    expect(jump, findsNothing);
    await tester.drag(list, const Offset(0, 400));
    await tester.pumpAndSettle();
    expect(jump, findsOneWidget);
    final before = controller.offset;
    await tester.pumpWidget(chat([
      ...messages(40),
      const ChatMessage(role: 'assistant', content: 'An answer', timestamp: '40'),
    ]));
    await tester.pumpAndSettle();
    expect(controller.offset, closeTo(before, 1));
    expect(jump, findsOneWidget);
    await tester.tap(jump);
    await tester.pumpAndSettle();
    expect(controller.position.extentAfter, lessThan(50));
    expect(jump, findsNothing);
    expect(tester.takeException(), isNull);
  });

  testWidgets(
    'one click reaches the end of a long conversation with varied heights',
    (tester) async {
      final items = List.generate(
        80,
        (i) => ChatMessage(
          role: 'user',
          content: List.filled(i < 40 ? 1 : 8, 'Message $i').join('\n'),
          timestamp: '$i',
        ),
      );
      await tester.pumpWidget(chat(items));
      await tester.pumpAndSettle();
      final controller = controllerOf(tester);
      expect(controller.position.extentAfter, lessThan(1));
      await tester.drag(find.byType(ListView), const Offset(0, 300));
      controller.jumpTo(0);
      await tester.pumpAndSettle();
      await tester.tap(find.byTooltip(L10n.t('chat_jump_to_latest')));
      await tester.pumpAndSettle();
      expect(controller.position.extentAfter, lessThan(50));
      expect(find.byTooltip(L10n.t('chat_jump_to_latest')), findsNothing);
    },
  );

  testWidgets('scrolling manually cancels an unfinished jump', (tester) async {
    await tester.pumpWidget(chat(messages(80)));
    await tester.pumpAndSettle();
    await tester.drag(find.byType(ListView), const Offset(0, 300));
    controllerOf(tester).jumpTo(0);
    await tester.pumpAndSettle();
    final jump = find.byTooltip(L10n.t('chat_jump_to_latest'));
    await tester.tap(jump);
    await tester.pump(const Duration(milliseconds: 100));
    await tester.drag(find.byType(ListView), const Offset(0, 200));
    await tester.pumpAndSettle();
    expect(jump, findsOneWidget);
    final controller = tester
        .widget<ListView>(find.byType(ListView))
        .controller!;
    final offset = controller.offset;
    await tester.pump(const Duration(seconds: 1));
    expect(controller.offset, closeTo(offset, 1));
    expect(tester.takeException(), isNull);
  });

  testWidgets('no jump button when the whole conversation fits', (
    tester,
  ) async {
    await tester.pumpWidget(chat(messages(1)));
    await tester.pumpAndSettle();
    expect(find.byTooltip(L10n.t('chat_jump_to_latest')), findsNothing);
  });

  testWidgets('button updates when the viewport grows without scrolling', (
    tester,
  ) async {
    await tester.binding.setSurfaceSize(const Size(600, 200));
    addTearDown(() => tester.binding.setSurfaceSize(null));
    await tester.pumpWidget(chat(messages(5)));
    await tester.pumpAndSettle();
    await tester.drag(find.byType(ListView), const Offset(0, 150));
    await tester.pumpAndSettle();
    expect(find.byTooltip(L10n.t('chat_jump_to_latest')), findsOneWidget);
    await tester.binding.setSurfaceSize(const Size(600, 1600));
    await tester.pumpAndSettle();
    expect(find.byTooltip(L10n.t('chat_jump_to_latest')), findsNothing);
  });
}
