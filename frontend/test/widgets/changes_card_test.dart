import 'package:flutter/material.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:flutter_test/flutter_test.dart';

import 'package:memo_flutter/core/api_client.dart';
import 'package:memo_flutter/core/l10n.dart';
import 'package:memo_flutter/models/agent.dart';
import 'package:memo_flutter/models/agent_timeline.dart';
import 'package:memo_flutter/models/chat.dart';
import 'package:memo_flutter/providers/chat_provider.dart';
import 'package:memo_flutter/widgets/chat_message_list.dart';

class _Api extends MemoApiClient {
  _Api() : super(baseUrl: 'http://fixture.invalid');
  final undone = <({String chat, String turn, String name})>[];

  @override
  Future<List<AgentFileChange>> agentTurnChanges(
          String chatId, String turnId) async =>
      const [
        AgentFileChange(name: 'a.go', added: 1, removed: 1, diff: '@@ -1 +1 @@\n-old line\n+new line'),
        AgentFileChange(name: 'logo.png', action: 'create', noText: true),
      ];

  @override
  Future<({List<String> restored, List<String> kept})> undoAgentTurn(
    String chatId,
    String turnId, {
    String name = '',
  }) async {
    undone.add((chat: chatId, turn: turnId, name: name));
    return name.isEmpty
        ? (restored: const ['a.go'], kept: const ['logo.png'])
        : (restored: [name], kept: const <String>[]);
  }
}

class _ActiveChat extends ActiveChatIdNotifier {
  @override
  Future<String> build() async => 'c1';
}

const _events = [
  AgentEvent(type: 'tool_executing', toolName: 'edit_file'),
  AgentEvent(type: 'tool_result', toolName: 'edit_file', result: 'ok'),
  AgentEvent(type: 'file_changes', turnId: 't1', files: [AgentFileChange(name: 'a.go', added: 1, removed: 1)]),
  AgentEvent(type: 'file_changes', turnId: 't1', files: [
    AgentFileChange(name: 'a.go', added: 12, removed: 3),
    AgentFileChange(name: 'logo.png', action: 'create', noText: true),
  ]),
];

Future<_Api> _pump(WidgetTester tester) async {
  tester.view.physicalSize = const Size(360, 900);
  tester.view.devicePixelRatio = 1;
  addTearDown(tester.view.reset);
  final api = _Api();
  final container = ProviderContainer(overrides: [
    apiClientProvider.overrideWithValue(api),
    activeChatIdProvider.overrideWith(_ActiveChat.new),
  ]);
  addTearDown(container.dispose);
  await container.read(activeChatIdProvider.future);
  await tester.pumpWidget(UncontrolledProviderScope(
    container: container,
    child: const MaterialApp(
      home: Scaffold(
        body: ChatMessageList(
          apiBaseUrl: 'http://localhost:8090',
          messages: [
            ChatMessage(
              role: 'assistant',
              content: 'tamam',
              timestamp: '12:00',
              agentEvents: _events,
            ),
          ],
        ),
      ),
    ),
  ));
  await tester.pumpAndSettle();
  return api;
}

void main() {
  test('only the last list of a turn is kept while it streams', () {
    var events = <AgentEvent>[];
    for (final ev in _events) {
      events = foldAgentEvent(events, ev);
    }
    expect(events.map((e) => e.type), ['tool_result', 'file_changes']);
    expect(fileChangesByTurn(events)['t1'], hasLength(2));
    // Saved messages hold plain maps.
    final stored = [for (final e in events) e.toJson()];
    expect(fileChangesByTurn(stored)['t1']!.first.added, 12);
    // Files that are back to how they were leave no card.
    expect(
      fileChangesByTurn(const [AgentEvent(type: 'file_changes', turnId: 't2')]),
      isEmpty,
    );
  });

  testWidgets('a reply lists the files it changed', (tester) async {
    await _pump(tester);
    expect(tester.takeException(), isNull);
    expect(find.text('a.go'), findsOneWidget);
    expect(find.text('+12'), findsOneWidget);
    expect(find.text('−3'), findsOneWidget);
    expect(find.text(L10n.t('changes_created')), findsOneWidget);
  });

  testWidgets('the differences open with a tap, and one file can be taken back', (tester) async {
    final api = await _pump(tester);
    await tester.tap(find.text(L10n.t('changes_open')));
    await tester.pumpAndSettle();
    expect(find.text('+new line'), findsOneWidget);
    expect(find.text('-old line'), findsOneWidget);

    await tester.tap(find.text(L10n.t('changes_undo_one')));
    await tester.pumpAndSettle();
    expect(api.undone, [(chat: 'c1', turn: 't1', name: 'a.go')]);
    expect(find.text(L10n.t('changes_undo_one')), findsNothing);
  });

  testWidgets('undo asks first and names what was left alone', (tester) async {
    final api = await _pump(tester);
    await tester.tap(find.text(L10n.t('changes_undo')));
    await tester.pumpAndSettle();
    expect(find.text(L10n.t('changes_undo_ask')), findsOneWidget);
    expect(api.undone, isEmpty);

    await tester.tap(find.text(L10n.t('agent_undo_confirm')));
    await tester.pumpAndSettle();
    expect(api.undone.single.name, '');
    expect(
      find.textContaining(L10n.t('changes_kept', {'files': 'logo.png'})),
      findsOneWidget,
    );
    expect(find.text(L10n.t('changes_state_undone')), findsOneWidget);
  });
}
