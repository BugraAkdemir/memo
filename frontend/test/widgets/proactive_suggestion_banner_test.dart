import 'dart:async';

import 'package:flutter/material.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:flutter_test/flutter_test.dart';

import 'package:memo_flutter/core/api_client.dart';
import 'package:memo_flutter/core/l10n.dart';
import 'package:memo_flutter/models/chat.dart';
import 'package:memo_flutter/providers/auth_gate_provider.dart';
import 'package:memo_flutter/providers/chat_provider.dart';
import 'package:memo_flutter/providers/learning_provider.dart';
import 'package:memo_flutter/widgets/proactive_suggestion_banner.dart';

Widget _wrap(Widget child, {required Stream<PendingProactiveSuggestion?> stream}) {
  return ProviderScope(
    overrides: [
      pendingProactiveSuggestionProvider.overrideWith((ref) => stream),
    ],
    child: MaterialApp(
      home: Scaffold(body: Stack(children: [child])),
    ),
  );
}

class _Api extends MemoApiClient {
  _Api() : super(baseUrl: 'http://127.0.0.1:1');
  final answers = <String>[];

  @override
  Future<Map<String, dynamic>?> getPendingSuggestion() async =>
      {'id': 's1', 'message': 'Time to write code?', 'pattern_id': 'p'};

  @override
  Future<void> respondToSuggestion(String id, String response) async => answers.add('$id:$response');
}

class _Chats extends ChatListNotifier {
  @override
  Future<List<ChatSession>> build() async => const [];
  @override
  Future<String> createNew() async => 'new-chat';
}

class _Active extends ActiveChatIdNotifier {
  @override
  Future<String> build() async => 'old-chat';
  @override
  Future<void> switchTo(String id) async => state = AsyncData(id);
}

void main() {
  // "Yes" used to close the card and do nothing else.
  testWidgets('yes opens a new chat with the suggestion, not sent', (tester) async {
    final api = _Api();
    var opened = 0;
    late WidgetRef outer;
    await tester.pumpWidget(
      ProviderScope(
        overrides: [
          apiClientProvider.overrideWithValue(api),
          chatListProvider.overrideWith(_Chats.new),
          activeChatIdProvider.overrideWith(_Active.new),
          pendingProactiveSuggestionProvider.overrideWith(
            (ref) => Stream.value(const PendingProactiveSuggestion(
              id: 's1',
              message: 'Time to write code?',
              patternId: 'p',
              action: 'suggest',
            )),
          ),
        ],
        child: MaterialApp(
          home: Scaffold(
            body: Consumer(
              builder: (context, ref, _) {
                outer = ref;
                ref.watch(activeChatIdProvider);
                return Stack(children: [ProactiveSuggestionBanner(onOpenChat: () => opened++)]);
              },
            ),
          ),
        ),
      ),
    );
    await tester.pump();
    await tester.tap(find.text(L10n.t('proactive_suggestion_accept')));
    await tester.pumpAndSettle();
    expect(api.answers, ['s1:evet']);
    expect(opened, 1);
    expect(outer.read(activeChatIdProvider).valueOrNull, 'new-chat');
    expect(outer.read(composerDraftProvider), contains('Time to write code?'));
  });

  testWidgets('a suggestion does not stay up after signing out', (tester) async {
    final gate = StreamController<AuthGateInfo>();
    final container = ProviderContainer(
      overrides: [
        apiClientProvider.overrideWithValue(_Api()),
        authGateProvider.overrideWith((ref) => gate.stream),
      ],
    );
    container.listen(authGateProvider, (_, _) {}); // AppShell holds it in the app
    Future<void> say(AuthGateState state) async {
      gate.add(AuthGateInfo(state));
      for (var i = 0; i < 4; i++) {
        await tester.pump(const Duration(milliseconds: 20));
      }
    }

    await say(AuthGateState.ok);
    await tester.pumpWidget(
      UncontrolledProviderScope(
        container: container,
        child: const MaterialApp(
          home: Scaffold(body: Stack(children: [ProactiveSuggestionBanner()])),
        ),
      ),
    );
    await say(AuthGateState.ok);
    expect(find.text('Time to write code?'), findsOneWidget);

    await say(AuthGateState.loginNeeded);
    expect(find.text('Time to write code?'), findsNothing);

    await tester.pumpWidget(const SizedBox());
    // Flutter before 3.50 looks for waiting timers before the tear-downs run.
    container.dispose();
    unawaited(gate.close());
  });

  testWidgets('renders nothing when there is no pending suggestion', (tester) async {
    await tester.pumpWidget(_wrap(
      const ProactiveSuggestionBanner(),
      stream: Stream.value(null),
    ));
    await tester.pump();

    expect(find.byType(ProactiveSuggestionBanner), findsOneWidget);
    expect(find.text(L10n.t('proactive_suggestion_accept')), findsNothing);
  });

  testWidgets('shows the suggestion message and all three response buttons', (tester) async {
    await tester.pumpWidget(_wrap(
      const ProactiveSuggestionBanner(),
      stream: Stream.value(const PendingProactiveSuggestion(
        id: 'sugg-1',
        message: 'Kod yazma zamanın geldi, başlayalım mı?',
        patternId: 'declared:21:00',
        action: 'suggest',
      )),
    ));
    await tester.pump();

    expect(find.text('Kod yazma zamanın geldi, başlayalım mı?'), findsOneWidget);
    expect(find.text(L10n.t('proactive_suggestion_accept')), findsOneWidget);
    expect(find.text(L10n.t('proactive_suggestion_not_now')), findsOneWidget);
    expect(find.text(L10n.t('proactive_suggestion_stop')), findsOneWidget);
  });
}
