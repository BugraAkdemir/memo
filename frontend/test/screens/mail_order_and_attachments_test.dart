import 'dart:async';
import 'dart:typed_data';

import 'package:dio/dio.dart';
import 'package:flutter/material.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:memo_flutter/core/api_client.dart';
import 'package:memo_flutter/core/l10n.dart';
import 'package:memo_flutter/models/mail.dart';
import 'package:memo_flutter/providers/auth_gate_provider.dart';
import 'package:memo_flutter/providers/chat_provider.dart';
import 'package:memo_flutter/screens/mail_screen.dart';
import 'package:memo_flutter/utils/mail_attachments.dart';

MailMessageDetail _mail(int seq, String subject, String from) => MailMessageDetail(
      seqNum: seq,
      uid: seq + 40,
      subject: subject,
      from: from,
      textBody: 'Text of $subject',
      attachments: const [MailAttachmentInfo(partId: '1', filename: '../fatura.pdf', size: 4)],
    );

class _Api extends MemoApiClient {
  _Api() : super(baseUrl: 'http://127.0.0.1:1');
  final open = <int, Completer<MailMessageDetail>>{};
  final uids = <int>[];
  final downloads = <String>[];
  int sends = 0;

  @override
  Future<List<MailAccount>> getMailAccounts() async =>
      const [MailAccount(id: 'owner', email: 'owner@example.com')];
  @override
  Future<MailWatcherStats> getMailStats() async => const MailWatcherStats();
  @override
  Future<Map<String, dynamic>> getTwinActivity() async => {};
  @override
  Stream<void> twinChangeStream({CancelToken? cancelToken}) => const Stream.empty();
  @override
  Future<({int total, List<MailMessageSummary> messages})> getMailInbox(
    String accountId, {
    int limit = 25,
  }) async =>
      (
        total: 2,
        messages: const [
          MailMessageSummary(seqNum: 1, uid: 41, subject: 'Slow mail', from: 'slow@example.com'),
          MailMessageSummary(seqNum: 2, uid: 42, subject: 'Quick mail', from: 'quick@example.com'),
        ],
      );
  @override
  Future<MailMessageDetail> getMailMessage(String accountId, int seqNum, {int uid = 0}) {
    uids.add(uid);
    return (open[seqNum] = Completer<MailMessageDetail>()).future;
  }

  @override
  Future<Uint8List> downloadMailAttachment(
    String accountId,
    int seqNum,
    String part, {
    int uid = 0,
  }) async {
    downloads.add('$accountId:$uid:$part');
    return Uint8List.fromList([1, 2, 3, 4]);
  }

  @override
  Future<void> sendMail({
    required String accountId,
    required List<String> to,
    List<String> cc = const [],
    required String subject,
    required String body,
    String inReplyTo = '',
  }) async {
    sends++;
    final options = RequestOptions(path: '/api/mail/send');
    throw DioException(
      requestOptions: options,
      type: DioExceptionType.badResponse,
      response: Response(
        requestOptions: options,
        statusCode: 502,
        data: {'error': 'mail_send_uncertain'},
      ),
    );
  }
}

Future<void> _mount(WidgetTester tester, _Api api, List<String> saved) async {
  L10n.setLocale(MemoLocale.en);
  tester.view.physicalSize = const Size(1600, 1200);
  tester.view.devicePixelRatio = 1;
  addTearDown(tester.view.reset);
  final container = ProviderContainer(
    overrides: [
      apiClientProvider.overrideWithValue(api),
      authGateProvider.overrideWith((ref) => Stream.value(const AuthGateInfo(AuthGateState.ok))),
      attachmentSaverProvider.overrideWithValue((name, bytes) async {
        saved.add('$name:${bytes.length}');
        return Uri.parse('content://downloads/1');
      }),
    ],
  );
  addTearDown(container.dispose);
  final gate = container.listen(authGateProvider, (_, _) {});
  addTearDown(gate.close);
  await container.read(authGateProvider.future);
  await tester.pumpWidget(
    UncontrolledProviderScope(
      container: container,
      child: const MaterialApp(home: Scaffold(body: MailScreen())),
    ),
  );
  await tester.pumpAndSettle();
}

void main() {
  testWidgets('a late answer does not replace the mail that was opened after it', (tester) async {
    final api = _Api();
    await _mount(tester, api, []);
    await tester.tap(find.text('Slow mail'));
    await tester.pump();
    await tester.tap(find.text('Quick mail'));
    await tester.pump();
    expect(api.uids, [41, 42]);

    api.open[2]!.complete(_mail(2, 'Quick mail', 'quick@example.com'));
    await tester.pumpAndSettle();
    expect(find.textContaining('Text of Quick mail'), findsOneWidget);

    api.open[1]!.complete(_mail(1, 'Slow mail', 'slow@example.com'));
    await tester.pumpAndSettle();
    expect(find.textContaining('Text of Quick mail'), findsOneWidget);
    expect(find.textContaining('Text of Slow mail'), findsNothing);

    await tester.tap(find.text(L10n.t('mail_reply')));
    await tester.pumpAndSettle();
    final to = tester
        .widgetList<TextField>(find.descendant(of: find.byType(AlertDialog), matching: find.byType(TextField)))
        .first;
    expect(to.controller!.text, 'quick@example.com');

    // The server took the mail and never answered: no second mail by reflex.
    await tester.tap(find.text(L10n.t('mail_send')));
    await tester.pumpAndSettle();
    expect(api.sends, 1);
    expect(find.text(L10n.t('mail_send_uncertain')), findsOneWidget);
    expect(find.text(L10n.t('mail_send_again')), findsOneWidget);
    await tester.pumpWidget(const SizedBox());
    await tester.pump();
  });

  testWidgets('an attachment is saved with a plain name', (tester) async {
    final api = _Api();
    final saved = <String>[];
    await _mount(tester, api, saved);
    await tester.tap(find.text('Quick mail'));
    await tester.pump();
    api.open[2]!.complete(_mail(2, 'Quick mail', 'quick@example.com'));
    await tester.pumpAndSettle();
    await tester.tap(find.text('../fatura.pdf'));
    await tester.pumpAndSettle();
    expect(api.downloads, ['owner:42:1']);
    expect(saved, ['fatura.pdf:4']);
    await tester.pumpWidget(const SizedBox());
    await tester.pump();
  });

  test('attachment names and what may be opened', () {
    expect(safeAttachmentName(r'C:\a\b.exe'), 'b.exe');
    expect(safeAttachmentName('../../.bashrc'), 'bashrc');
    expect(safeAttachmentName('a\r\nb.txt'), 'ab.txt');
    expect(safeAttachmentName('...'), L10n.t('mail_attachment_unnamed'));
    expect(safeAttachmentName('${'a' * 400}.pdf').endsWith('.pdf'), isTrue);
    for (final name in ['a.pdf', 'B.PNG', 'x.docx']) {
      expect(canOpenAttachment(name), isTrue, reason: name);
    }
    for (final name in ['a.exe', 'run.sh', 'x.docm', 'page.html', 'app.desktop', 'pdf', 'a.pdf.scr']) {
      expect(canOpenAttachment(name), isFalse, reason: name);
    }
  });
}
