import 'package:dio/dio.dart';
import 'package:flutter/material.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:memo_flutter/core/api_client.dart';
import 'package:memo_flutter/core/l10n.dart';
import 'package:memo_flutter/models/mcp.dart';
import 'package:memo_flutter/widgets/mcp/mcp_approval_dialog.dart';

class _Api extends MemoApiClient {
  _Api() : super(baseUrl: 'http://memo.test');

  final answers = <bool>[];
  int? failWith; // HTTP status of the next answer; 0 is "no connection"
  List<McpApproval> waiting = [_mail()];

  @override
  Future<List<McpApproval>> getMcpApprovals() async => waiting;

  @override
  Future<void> resolveMcpApproval(String id, {required bool approve}) async {
    final options = RequestOptions(path: '/api/mcp/approvals/$id');
    if (failWith == 0) {
      throw DioException(requestOptions: options, type: DioExceptionType.connectionError);
    }
    if (failWith != null) {
      throw DioException(
        requestOptions: options,
        type: DioExceptionType.badResponse,
        response: Response(requestOptions: options, statusCode: failWith),
      );
    }
    answers.add(approve);
  }
}

McpApproval _mail({int? expiresIn = 50}) => McpApproval(
  id: 'a1',
  client: 'codex',
  tool: 'mail_send',
  message: 'the whole question',
  fields: const [
    McpApprovalField(name: 'to', value: 'boss@example.com'),
    McpApprovalField(name: 'subject', value: 'Friday'),
    McpApprovalField(name: 'body', value: 'See you\nat ten.', cut: 12),
  ],
  expiresIn: expiresIn,
);

void main() {
  setUp(() => L10n.setLocale(MemoLocale.en));

  Future<List<bool?>> open(WidgetTester tester, _Api api, {int? expiresIn = 50}) async {
    final results = <bool?>[];
    await tester.pumpWidget(
      MaterialApp(
        home: Scaffold(
          body: Builder(
            builder: (context) => TextButton(
              onPressed: () async {
                results.add(
                  await showDialog<bool>(
                    context: context,
                    builder: (_) => McpApprovalDialog(approval: _mail(expiresIn: expiresIn), api: api),
                  ),
                );
              },
              child: const Icon(Icons.open_in_new),
            ),
          ),
        ),
      ),
    );
    await tester.tap(find.byType(TextButton));
    await tester.pump();
    await tester.pump(const Duration(milliseconds: 400));
    return results;
  }

  testWidgets('shows the recipient above the readable text and sends the answer', (tester) async {
    final api = _Api();
    final results = await open(tester, api);

    final to = tester.getTopLeft(find.text('boss@example.com')).dy;
    final body = tester.getTopLeft(find.text('See you\nat ten.')).dy;
    expect(to, lessThan(body));
    expect(find.text(L10n.t('mcp_approval_tool_mail_send')), findsOneWidget);
    expect(find.text(L10n.t('mcp_approval_field_to')), findsOneWidget);
    expect(find.text(L10n.t('mcp_approval_cut', {'n': '12'})), findsOneWidget);

    await tester.tap(find.text(L10n.t('mcp_approval_allow')));
    await tester.pumpAndSettle();
    expect(api.answers, [true]);
    expect(results, [true]);
  });

  testWidgets('a late answer says that nothing was sent', (tester) async {
    final api = _Api()..failWith = 410;
    final results = await open(tester, api);
    await tester.tap(find.text(L10n.t('mcp_approval_allow')));
    await tester.pumpAndSettle();

    expect(find.text(L10n.t('mcp_approval_expired')), findsOneWidget);
    expect(find.text(L10n.t('mcp_approval_allow')), findsNothing);
    await tester.tap(find.text(L10n.t('mcp_approval_close')));
    await tester.pumpAndSettle();
    expect(results, [null]);
  });

  testWidgets('counts down and stops offering an answer at zero', (tester) async {
    await open(tester, _Api(), expiresIn: 2);
    expect(find.text(L10n.t('mcp_approval_left', {'s': '2'})), findsOneWidget);
    await tester.pump(const Duration(seconds: 1));
    expect(find.text(L10n.t('mcp_approval_left', {'s': '1'})), findsOneWidget);
    await tester.pump(const Duration(seconds: 1));
    expect(find.text(L10n.t('mcp_approval_expired')), findsOneWidget);
    expect(find.text(L10n.t('mcp_approval_allow')), findsNothing);
  });

  testWidgets('notices that the call was answered somewhere else', (tester) async {
    final api = _Api()..waiting = [];
    await open(tester, api);
    for (var i = 0; i < 3; i++) {
      await tester.pump(const Duration(seconds: 1));
    }
    await tester.pump();
    expect(find.text(L10n.t('mcp_approval_gone')), findsOneWidget);
  });

  testWidgets('a lost connection can be tried again', (tester) async {
    final api = _Api()..failWith = 0;
    await open(tester, api);
    await tester.tap(find.text(L10n.t('mcp_approval_allow')));
    await tester.pumpAndSettle();
    expect(find.text(L10n.t('friendly_error_network')), findsOneWidget);

    api.failWith = null;
    await tester.tap(find.text(L10n.t('mcp_approval_allow')));
    await tester.pumpAndSettle();
    expect(api.answers, [true]);
  });

  test('reads the fields and tolerates an older backend', () {
    final ap = McpApproval.fromJson({
      'id': 'x',
      'client': 'codex',
      'tool': 'telegram_send',
      'message': 'm',
      'expires_in': 40,
      'fields': [
        {'name': 'text', 'value': 'hi', 'cut': 3},
      ],
    });
    expect(ap.expiresIn, 40);
    expect(ap.fields.single.cut, 3);
    final old = McpApproval.fromJson({'id': 'x', 'client': 'c', 'tool': 't', 'message': 'm'});
    expect(old.fields, isEmpty);
    expect(old.expiresIn, isNull);
  });
}
