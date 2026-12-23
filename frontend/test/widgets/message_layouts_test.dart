import 'package:flutter/material.dart';
import 'package:flutter/services.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:shared_preferences/shared_preferences.dart';

import 'package:memo_flutter/core/l10n.dart';
import 'package:memo_flutter/core/theme.dart';
import 'package:memo_flutter/models/chat.dart';
import 'package:memo_flutter/providers/settings_provider.dart';
import 'package:memo_flutter/widgets/chat_message_list.dart';
import 'package:memo_flutter/widgets/code_block.dart';
import 'package:memo_flutter/widgets/memo_look.dart';

const _code = 'for i in range(3):\n    print("satır", i)';
const _messages = [
  ChatMessage(role: 'user', content: 'Bir döngü yazar mısın?', timestamp: '14:02'),
  ChatMessage(
    role: 'assistant',
    content: 'Elbette:\n\n```python\n$_code\n```\n\n- **kısa** ve `net`',
    timestamp: '14:02',
    memoryUsed: 1,
  ),
];

void main() {
  tearDown(() => MemoTheme.activate(const Appearance(), Brightness.light));

  Future<void> pump(WidgetTester tester, {double width = 1000}) async {
    tester.view.physicalSize = Size(width, 900);
    tester.view.devicePixelRatio = 1;
    addTearDown(tester.view.reset);
    await tester.pumpWidget(
      MaterialApp(
        theme: MemoTheme.themeData,
        darkTheme: MemoTheme.darkThemeData,
        home: const Scaffold(
          body: ChatMessageList(
            apiBaseUrl: 'http://memo.test',
            messages: _messages,
            isTyping: true,
            streamingContent: 'Yazıyorum…',
          ),
        ),
      ),
    );
    await tester.pump(const Duration(milliseconds: 300));
  }

  for (final design in MemoDesign.values) {
    for (final width in [340.0, 1200.0]) {
      testWidgets('${design.name}: a conversation fits at ${width.toInt()} px', (tester) async {
        MemoTheme.activate(Appearance(design: design), Brightness.light);
        await pump(tester, width: width);
        expect(tester.takeException(), isNull);
        expect(find.text('Bir döngü yazar mısın?'), findsOneWidget);
        expect(find.byType(CodeBlock), findsOneWidget);
        expect(find.text('Yazıyorum…'), findsOneWidget);
      });
    }
  }

  testWidgets('code keeps its monospaced font and has its own copy button', (tester) async {
    String? copied;
    tester.binding.defaultBinaryMessenger.setMockMethodCallHandler(
      SystemChannels.platform,
      (call) async {
        if (call.method == 'Clipboard.setData') {
          copied = (call.arguments as Map)['text'] as String;
        }
        return null;
      },
    );
    addTearDown(() => tester.binding.defaultBinaryMessenger
        .setMockMethodCallHandler(SystemChannels.platform, null));

    await pump(tester);
    final code = tester.widget<SelectableText>(
      find.descendant(of: find.byType(CodeBlock), matching: find.byType(SelectableText)),
    );
    expect(code.data, _code);
    expect(code.style!.fontFamily, MemoTheme.monoFont);
    expect(find.text('python'), findsOneWidget);

    await tester.tap(find.byKey(const Key('code_block_copy')));
    await tester.pump();
    expect(copied, _code, reason: 'the code alone, without the fences');
    expect(find.text(L10n.t('copied')), findsOneWidget);
    await tester.pump(const Duration(seconds: 3));
    expect(find.text(L10n.t('copied')), findsNothing);
  });

  testWidgets('switching the look re-colours everything and keeps what is on screen', (tester) async {
    SharedPreferences.setMockInitialValues({});
    final prefs = await SharedPreferences.getInstance();
    final draft = TextEditingController();
    addTearDown(draft.dispose);

    await tester.pumpWidget(ProviderScope(
      overrides: [prefsProvider.overrideWithValue(prefs)],
      child: MemoLook(
        builder: (context, look) => MaterialApp(
          theme: look.light,
          darkTheme: look.dark,
          themeMode: look.mode,
          home: Scaffold(
            body: Column(children: [
              TextField(controller: draft),
              const _AccentMark(),
            ]),
          ),
        ),
      ),
    ));
    await tester.enterText(find.byType(TextField), 'yarım kalan cümle');
    final field = tester.state<EditableTextState>(find.byType(EditableText));
    final before = tester.widget<Icon>(find.byType(Icon)).color;

    final container = ProviderScope.containerOf(tester.element(find.byType(TextField)));
    await container.read(appearanceProvider.notifier).setDesign(MemoDesign.soft);
    await tester.pumpAndSettle();

    final after = tester.widget<Icon>(find.byType(Icon)).color;
    expect(after, isNot(before));
    expect(after, MemoTheme.accent, reason: 'a const widget without a theme lookup is rebuilt too');
    expect(draft.text, 'yarım kalan cümle');
    expect(identical(tester.state<EditableTextState>(find.byType(EditableText)), field), isTrue);
  });
}

class _AccentMark extends StatelessWidget {
  const _AccentMark();
  @override
  Widget build(BuildContext context) => Icon(Icons.star, color: MemoTheme.accent);
}
