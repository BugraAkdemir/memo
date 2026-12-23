import 'package:flutter/material.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:flutter_test/flutter_test.dart';

import 'package:memo_flutter/core/api_client.dart';
import 'package:memo_flutter/core/l10n.dart';
import 'package:memo_flutter/models/agent.dart';
import 'package:memo_flutter/providers/chat_provider.dart';
import 'package:memo_flutter/widgets/agent/undo_agent_edit.dart';

// Test-only trigger label; named so it reads as a fixture, not UI copy.
const _undoButtonLabel = 'undo';

class _Api extends MemoApiClient {
  _Api(this.info) : super(baseUrl: 'http://fixture.invalid');
  final AgentUndoInfo? info;
  final undone = <({String chat, String id, bool keepBoth})>[];

  @override
  Future<AgentUndoInfo?> peekAgentUndo(String chatId) async => info;

  @override
  Future<AgentUndoInfo> undoAgentEdit(
    String chatId,
    String id, {
    bool keepBoth = false,
  }) async {
    undone.add((chat: chatId, id: id, keepBoth: keepBoth));
    return AgentUndoInfo(
      id: id,
      name: info!.name,
      action: info!.action,
      changedSince: info!.changedSince,
      keptAs: keepBoth ? '/work/${info!.name}.before-memo' : '',
    );
  }
}

Future<_Api> _undo(WidgetTester tester, AgentUndoInfo? info) async {
  final api = _Api(info);
  await tester.pumpWidget(
    ProviderScope(
      overrides: [apiClientProvider.overrideWithValue(api)],
      child: MaterialApp(
        home: Scaffold(
          body: Consumer(
            builder: (context, ref, _) => TextButton(
              onPressed: () => undoAgentEditWithQuestion(context, ref, 'chat-1'),
              child: const Text(_undoButtonLabel),
            ),
          ),
        ),
      ),
    ),
  );
  await tester.tap(find.text(_undoButtonLabel));
  await tester.pumpAndSettle();
  return api;
}

void main() {
  testWidgets('asks with the file name, then names it again', (tester) async {
    final api = await _undo(
      tester,
      const AgentUndoInfo(id: '7', name: 'a.go', action: 'modify'),
    );
    expect(find.text('a.go'), findsOneWidget);
    expect(find.text(L10n.t('agent_undo_ask_modify')), findsOneWidget);
    expect(api.undone, isEmpty);

    await tester.tap(find.text(L10n.t('agent_undo_confirm')));
    await tester.pumpAndSettle();
    expect(api.undone, [(chat: 'chat-1', id: '7', keepBoth: false)]);
    expect(find.text(L10n.t('agent_undone', {'file': 'a.go'})), findsOneWidget);
  });

  testWidgets('cancel leaves everything as it is', (tester) async {
    final api = await _undo(
      tester,
      const AgentUndoInfo(id: '7', name: 'a.go', action: 'create'),
    );
    expect(find.text(L10n.t('agent_undo_ask_create')), findsOneWidget);
    await tester.tap(find.text(L10n.t('cancel')));
    await tester.pumpAndSettle();
    expect(api.undone, isEmpty);
  });

  testWidgets('a file changed since is kept, with the old version next to it',
      (tester) async {
    final api = await _undo(
      tester,
      const AgentUndoInfo(
        id: '7',
        name: 'a.go',
        action: 'modify',
        changedSince: true,
      ),
    );
    expect(find.text(L10n.t('agent_undo_changed')), findsOneWidget);
    await tester.tap(find.text(L10n.t('agent_undo_keep_both')));
    await tester.pumpAndSettle();
    expect(api.undone.single.keepBoth, isTrue);
    expect(
      find.text(L10n.t(
        'agent_undone_kept',
        {'file': 'a.go', 'old': 'a.go.before-memo'},
      )),
      findsOneWidget,
    );
  });

  testWidgets('says when there is nothing to undo', (tester) async {
    await _undo(tester, null);
    expect(find.text(L10n.t('agent_undo_nothing')), findsOneWidget);
  });
}
