import 'dart:typed_data';

import 'package:flutter/material.dart';
import 'package:flutter_markdown_plus/flutter_markdown_plus.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:memo_flutter/core/api_client.dart';
import 'package:memo_flutter/core/local_key.dart';
import 'package:memo_flutter/models/chat.dart';
import 'package:memo_flutter/providers/chat_provider.dart';
import 'package:memo_flutter/utils/mail_attachments.dart';
import 'package:memo_flutter/widgets/chat_message_list.dart';

class _Api extends MemoApiClient {
  _Api() : super(baseUrl: 'http://127.0.0.1:8090');

  final asked = <String>[];

  @override
  Future<(String, Uint8List)> downloadSharedFile(String path) async {
    asked.add(path);
    return ('../rapor.pdf', Uint8List.fromList([1, 2, 3]));
  }
}

void main() {
  // The browser that opens such a link elsewhere cannot show Memo's key.
  testWidgets('where Memo has a key the window saves a shared file itself', (tester) async {
    debugReadLocalKey = () => 'a' * 64;
    addTearDown(() => debugReadLocalKey = null);
    final api = _Api();
    final saved = <String, List<int>>{};
    await tester.pumpWidget(ProviderScope(
      overrides: [
        apiClientProvider.overrideWithValue(api),
        attachmentSaverProvider.overrideWithValue((name, bytes) async {
          saved[name] = bytes;
          return Uri.file('/home/ayse/$name');
        }),
      ],
      child: const MaterialApp(
        home: Scaffold(
          body: ChatMessageList(
            apiBaseUrl: 'http://127.0.0.1:8090',
            messages: [
              ChatMessage(
                role: 'assistant',
                content: '[rapor.pdf indir](/api/files/outbox/abc)',
                timestamp: '12:00',
              ),
            ],
          ),
        ),
      ),
    ));
    await tester.pumpAndSettle();
    tester.widget<MarkdownBody>(find.byType(MarkdownBody)).onTapLink!('rapor.pdf indir', '/api/files/outbox/abc', '');
    await tester.pumpAndSettle();
    expect(api.asked, ['/api/files/outbox/abc']);
    expect(saved, {'rapor.pdf': [1, 2, 3]});
    expect(find.textContaining('/home/ayse/rapor.pdf'), findsOneWidget);
  });
}
