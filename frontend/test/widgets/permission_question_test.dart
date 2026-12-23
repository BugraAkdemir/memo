import 'package:flutter/material.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:flutter_test/flutter_test.dart';

import 'package:memo_flutter/core/api_client.dart';
import 'package:memo_flutter/core/l10n.dart';
import 'package:memo_flutter/models/agent.dart';
import 'package:memo_flutter/providers/chat_provider.dart';
import 'package:memo_flutter/widgets/agent/permission_details.dart';
import 'package:memo_flutter/widgets/agent/permission_dialog.dart';

// Test-only trigger label; named so it reads as a fixture, not UI copy.
const _openButtonLabel = 'open';

class _Api extends MemoApiClient {
  _Api() : super(baseUrl: 'http://fixture.invalid');

  final answers = <({String policy, String reason})>[];
  final seen = <bool>[];
  int? waitSecs = 900;

  @override
  Future<void> handleAgentPermission(
    String requestId,
    String policy, {
    String reason = '',
  }) async =>
      answers.add((policy: policy, reason: reason));

  @override
  Future<int?> agentPermissionSeen(
    String requestId, {
    required bool visible,
  }) async {
    seen.add(visible);
    return waitSecs;
  }
}

Future<_Api> _open(
  WidgetTester tester,
  AgentEvent event, {
  Size? size,
  int? waitSecs = 900,
}) async {
  if (size != null) {
    tester.view.physicalSize = size;
    tester.view.devicePixelRatio = 1;
    addTearDown(tester.view.reset);
  }
  final api = _Api()..waitSecs = waitSecs;
  final container = ProviderContainer(
    overrides: [apiClientProvider.overrideWithValue(api)],
  );
  addTearDown(container.dispose);
  container.read(isSendingProvider.notifier).state = true;
  await tester.pumpWidget(
    UncontrolledProviderScope(
      container: container,
      child: MaterialApp(
        home: Scaffold(
          body: Builder(
            builder: (context) => TextButton(
              onPressed: () => showDialog<void>(
                context: context,
                builder: (_) => PermissionDialog(event: event),
              ),
              child: const Text(_openButtonLabel),
            ),
          ),
        ),
      ),
    ),
  );
  await tester.tap(find.text(_openButtonLabel));
  await tester.pump();
  await tester.pump(const Duration(milliseconds: 400));
  return api;
}

AgentEvent _command({String? risk, String? riskDetail, String? remember}) =>
    AgentEvent(
      type: 'permission_request',
      requestId: 'r1',
      toolName: 'run_command',
      dangerLevel: 'dangerous',
      args: const {'command': 'npm test -- --run', 'cwd': 'web'},
      cwd: '/work/app',
      risk: risk,
      riskDetail: riskDetail,
      remember: remember,
      waitSecs: 60,
    );

void main() {
  tearDown(() => L10n.setLocale(MemoLocale.en));

  testWidgets('a command shows itself and the folder it runs in', (tester) async {
    final api = await _open(tester, _command(remember: 'command'));
    expect(find.text('npm test -- --run'), findsOneWidget);
    expect(find.text('/work/app/web'), findsOneWidget);
    // An everyday command carries no alarm.
    expect(find.text(L10n.t('permission_warning')), findsNothing);

    await tester.tap(find.text(L10n.t('allow_short')));
    await tester.pumpAndSettle();
    expect(api.answers, [(policy: 'allow_once', reason: '')]);
    expect(find.byType(PermissionDialog), findsNothing);
  });

  testWidgets('leaving the project is said, and always is not offered',
      (tester) async {
    await _open(tester, _command(risk: 'outside', riskDetail: '/work/other'));
    expect(
      find.text(L10n.t('permission_risk_outside', {'detail': '/work/other'})),
      findsOneWidget,
    );
    expect(find.byType(CheckboxListTile), findsNothing);
  });

  testWidgets('the box makes the yes last', (tester) async {
    final api = await _open(tester, _command(remember: 'command'));
    await tester.tap(find.text(L10n.t('permission_always_command')));
    await tester.pump();
    await tester.tap(find.text(L10n.t('allow_short')));
    await tester.pumpAndSettle();
    expect(api.answers.single.policy, 'allow_forever');
  });

  testWidgets('a refusal can say why', (tester) async {
    final api = await _open(tester, _command());
    await tester.tap(find.text(L10n.t('permission_deny_reason')));
    await tester.pump();
    await tester.enterText(find.byType(TextField), ' run make instead ');
    await tester.tap(find.text(L10n.t('permission_send_refusal')));
    await tester.pumpAndSettle();
    expect(api.answers, [(policy: 'deny_once', reason: 'run make instead')]);
  });

  testWidgets('an edit shows the file and its changed lines', (tester) async {
    final lines = [for (var i = 0; i < 60; i++) '+line $i'];
    await _open(
      tester,
      AgentEvent(
        type: 'permission_request',
        requestId: 'r2',
        toolName: 'edit_file',
        dangerLevel: 'medium',
        args: const {'path': 'lib/a.dart', 'old_string': 'x', 'new_string': 'y'},
        cwd: '/work/app',
        preview: 'lib/a.dart: 60 lines added, 1 lines removed\n'
            '```diff\n-old line\n${lines.join('\n')}\n```',
        remember: 'tool',
      ),
    );
    expect(find.text('lib/a.dart'), findsOneWidget);
    expect(find.text('-old line'), findsOneWidget);
    // Folded away, but said, and a tap opens it.
    expect(find.text('+line 59'), findsNothing);
    final all = find.text(L10n.t('permission_show_all_lines', {'n': '61'}));
    await tester.ensureVisible(all);
    await tester.tap(all);
    await tester.pump();
    expect(find.text('+line 59'), findsOneWidget);
  });

  testWidgets('a tool without a preview lists its arguments, not its keys',
      (tester) async {
    await _open(
      tester,
      const AgentEvent(
        type: 'permission_request',
        requestId: 'r3',
        toolName: 'configure_provider',
        dangerLevel: 'dangerous',
        args: {'type': 'openai', 'model': 'gpt', 'api_key': 'sk-123'},
      ),
    );
    expect(find.text('openai'), findsOneWidget);
    expect(find.text('gpt'), findsOneWidget);
    expect(find.text('sk-123'), findsNothing);
    expect(find.text(L10n.t('permission_secret_hidden')), findsOneWidget);
  });

  testWidgets('the question tells the backend it is seen and counts down from its answer',
      (tester) async {
    final api = await _open(tester, _command());
    expect(api.seen, [true]);
    await tester.pump(const Duration(seconds: 1));
    expect(find.textContaining(RegExp('15:00|14:5')), findsOneWidget);
  });

  testWidgets('a question nobody answered closes without sending a refusal',
      (tester) async {
    final api = await _open(tester, _command(), waitSecs: 0);
    await tester.pump(const Duration(seconds: 1));
    await tester.pumpAndSettle();
    expect(find.byType(PermissionDialog), findsNothing);
    expect(api.answers, isEmpty);
  });

  for (final locale in MemoLocale.values) {
    testWidgets('fits a small phone ($locale)', (tester) async {
      L10n.setLocale(locale);
      await _open(
        tester,
        _command(risk: 'destructive', riskDetail: 'rm', remember: 'command'),
        size: const Size(360, 640),
      );
      expect(tester.takeException(), isNull);
      expect(find.text(L10n.t('allow_short')), findsOneWidget);
      expect(find.text(L10n.t('deny')), findsOneWidget);
      expect(find.text(L10n.t('permission_deny_reason')), findsOneWidget);
    });
  }

  test('folder of a command', () {
    expect(permissionFolder('/work/app', null), '/work/app');
    expect(permissionFolder('/work/app', 'web'), '/work/app/web');
    expect(permissionFolder('/work/app', '/tmp'), '/tmp');
    expect(permissionFolder(r'C:\work', 'web'), r'C:\work\web');
    expect(permissionFolder(null, 'web'), 'web');
  });
}
