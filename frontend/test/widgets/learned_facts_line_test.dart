import 'package:flutter/material.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:memo_flutter/core/api_client.dart';
import 'package:memo_flutter/core/l10n.dart';
import 'package:memo_flutter/models/gpu_info.dart';
import 'package:memo_flutter/models/memory_lifecycle.dart';
import 'package:memo_flutter/providers/chat_provider.dart';
import 'package:memo_flutter/widgets/memory/delete_chat_dialog.dart';
import 'package:memo_flutter/widgets/memory/learned_facts_line.dart';

MemorySearchResult _fact(String id, String text, String chat) =>
    MemorySearchResult.fromJson({
      'id': id,
      'content': text,
      'session_id': chat,
    });

class _Api extends MemoApiClient {
  _Api() : super(baseUrl: 'http://memo.test');

  List<MemorySearchResult> learned = [_fact('old', 'known before', 'c1')];
  final undone = <String>[];
  ChatMemories kept = const ChatMemories(facts: 1, messages: 4);

  @override
  Future<List<MemorySearchResult>> listLearnedFacts({int limit = 20}) async =>
      learned;

  @override
  Future<bool> undoLearnedFact(String id) async {
    undone.add(id);
    return true;
  }

  @override
  Future<ChatMemories> memoriesFromChat(String chatId) async => kept;
}

class _ActiveChat extends ActiveChatIdNotifier {
  @override
  Future<String> build() async => 'c1';
}

void main() {
  testWidgets('shows what was learned in this chat, with an undo', (
    tester,
  ) async {
    final api = _Api();
    await tester.pumpWidget(
      ProviderScope(
        overrides: [
          apiClientProvider.overrideWithValue(api),
          activeChatIdProvider.overrideWith(_ActiveChat.new),
        ],
        child: const MaterialApp(home: Scaffold(body: LearnedFactsLine())),
      ),
    );
    await tester.pumpAndSettle();
    final container = ProviderScope.containerOf(
      tester.element(find.byType(LearnedFactsLine)),
    );
    container.read(isSendingProvider.notifier).state = true;
    await tester.pump();
    container.read(isSendingProvider.notifier).state = false;
    await tester.pump();
    api.learned = [
      _fact('new', 'User has a cat', 'c1'),
      _fact('elsewhere', 'User plays chess', 'c2'),
      ...api.learned,
    ];
    await tester.pump(const Duration(seconds: 5));
    await tester.pump();

    String line(String text) =>
        L10n.t('memory_learned_line', {'text': text});
    expect(find.text(line('User has a cat')), findsOneWidget);
    expect(find.text(line('User plays chess')), findsNothing);
    expect(find.text(line('known before')), findsNothing);

    await tester.tap(find.text(L10n.t('memory_learned_undo')));
    await tester.pumpAndSettle();
    expect(api.undone, ['new']);
    expect(find.byKey(const Key('learnedFactsLine')), findsNothing);
  });

  group('deleting a chat', () {
    Future<Object?> ask(
      WidgetTester tester,
      _Api api, {
      bool tick = false,
    }) async {
      Object? answer = 'open';
      await tester.pumpWidget(
        ProviderScope(
          overrides: [apiClientProvider.overrideWithValue(api)],
          child: MaterialApp(
            home: Builder(
              builder: (context) => TextButton(
                onPressed: () async {
                  answer = await showDialog<bool>(
                    context: context,
                    builder: (_) =>
                        const DeleteChatDialog(chatId: 'c1', title: 'Trip'),
                  );
                },
                child: const Icon(Icons.delete),
              ),
            ),
          ),
        ),
      );
      await tester.tap(find.byIcon(Icons.delete));
      await tester.pumpAndSettle();
      expect(
        find.byType(Checkbox),
        api.kept.isEmpty ? findsNothing : findsOneWidget,
      );
      if (tick) {
        await tester.tap(find.byType(Checkbox));
        await tester.pumpAndSettle();
      }
      await tester.tap(find.text(L10n.t('delete')));
      await tester.pumpAndSettle();
      return answer;
    }

    testWidgets('forgets what was learned only when asked to', (tester) async {
      expect(await ask(tester, _Api()), isFalse);
    });

    testWidgets('forgets it with the box ticked', (tester) async {
      expect(await ask(tester, _Api(), tick: true), isTrue);
    });

    testWidgets('asks nothing when there is nothing to forget', (tester) async {
      final api = _Api()..kept = const ChatMemories();
      expect(await ask(tester, api), isFalse);
    });
  });
}
