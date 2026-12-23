import 'package:flutter/material.dart';
import 'package:flutter_test/flutter_test.dart';

import 'package:memo_flutter/core/l10n.dart';
import 'package:memo_flutter/models/chat.dart';
import 'package:memo_flutter/widgets/chat_message_list.dart';

void main() {
  // A file sent without a message left an empty bubble with no trace of the file.
  testWidgets('a message shows the document it came with, and how much was read', (tester) async {
    tester.view.physicalSize = const Size(360, 640);
    tester.view.devicePixelRatio = 1.0;
    addTearDown(tester.view.reset);
    const longName = 'a very long name of a contract that does not fit on a phone.pdf';
    await tester.pumpWidget(const MaterialApp(
      home: Scaffold(
        body: ChatMessageList(
          apiBaseUrl: 'http://localhost:8090',
          messages: [
            ChatMessage(
              role: 'user',
              content: '',
              fileName: longName,
              fileReadPercent: 42,
              timestamp: '12:00',
            ),
            ChatMessage(role: 'assistant', content: 'read it', timestamp: '12:01'),
          ],
        ),
      ),
    ));
    await tester.pumpAndSettle();
    expect(tester.takeException(), isNull);
    expect(find.text(longName), findsOneWidget);
    expect(find.text(L10n.t('file_read_partly', {'n': '42'})), findsOneWidget);
  });
}
