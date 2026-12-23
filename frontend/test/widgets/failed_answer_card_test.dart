import 'package:flutter/material.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:shared_preferences/shared_preferences.dart';

import 'package:memo_flutter/core/api_client.dart';
import 'package:memo_flutter/core/l10n.dart';
import 'package:memo_flutter/models/chat.dart';
import 'package:memo_flutter/models/orchestra_config.dart';
import 'package:memo_flutter/models/provider_config.dart';
import 'package:memo_flutter/providers/auth_gate_provider.dart';
import 'package:memo_flutter/providers/chat_provider.dart';
import 'package:memo_flutter/providers/only_this_computer_provider.dart';
import 'package:memo_flutter/providers/orchestra_provider.dart';
import 'package:memo_flutter/providers/provider_provider.dart';
import 'package:memo_flutter/providers/settings_provider.dart';
import 'package:memo_flutter/providers/tasklist_provider.dart';
import 'package:memo_flutter/widgets/failed_answer_card.dart';

const _failed = [
  ChatMessage(role: 'user', content: 'hello?', timestamp: ''),
  ChatMessage(role: 'assistant', content: '⚠️ The provider has a problem.', timestamp: ''),
];

/// A question and an answer that ended like this.
List<ChatMessage> _answered(String content, {List<dynamic>? events}) => [
      _failed.first,
      ChatMessage(role: 'assistant', content: content, timestamp: '', agentEvents: events),
    ];

class _Api extends MemoApiClient {
  _Api() : super(baseUrl: 'http://memo.test');
  final switches = <String>[];

  @override
  Future<String> getActiveProvider() async => 'Cloud';
  @override
  Future<List<ProviderConfig>> getProviders() async => const [
        ProviderConfig(type: 'openai', name: 'Cloud', model: 'big', enabled: true),
        ProviderConfig(type: 'ollama', name: 'Ollama', model: 'llama3', enabled: true, onThisComputer: true),
        ProviderConfig(type: 'codex-cli', name: 'Codex', model: 'codex', enabled: true),
      ];
  @override
  Future<void> setProviderModel(String name, String model, {bool activate = false}) async =>
      switches.add('$name/$model');
  @override
  Future<void> setActiveProvider(String type) async {}
  @override
  Future<void> setChatCLIProvider(String chatId, String cliProvider) async {}
}

class _Messages extends MessagesNotifier {
  _Messages(this.messages, this.asked, this.sent);
  final List<ChatMessage> messages;
  final List<int> asked;
  final List<String> sent;
  @override
  Future<List<ChatMessage>> build() async => messages;
  @override
  Future<void> askAgain(int index, {String? newText}) async => asked.add(index);
  @override
  Future<bool> sendMessage(String message) async {
    sent.add(message);
    return true;
  }
}

class _Chat extends ActiveChatIdNotifier {
  @override
  Future<String> build() async => 'c1';
}

class _Orchestra extends OrchestraConfigNotifier {
  _Orchestra(this.on);
  final bool on;
  @override
  Future<OrchestraConfig> build() async => OrchestraConfig(enabled: on);
}

class _OnlyHere extends OnlyThisComputerNotifier {
  _OnlyHere(this.on);
  final bool on;
  @override
  Future<OnlyThisComputer?> build() async => OnlyThisComputer(enabled: on);
}

class _Active extends ActiveProviderNotifier {
  @override
  Future<String> build() async => 'Cloud';
}

Finder get button => find.text(L10n.t('failed_answer_other_model'));
Finder get goOn => find.text(L10n.t('failed_answer_go_on'));

void main() {
  Future<(_Api, List<int>, List<String>)> pump(
    WidgetTester tester, {
    List<ChatMessage> messages = _failed,
    bool orchestra = false,
    bool onlyHere = false,
    MemoLocale locale = MemoLocale.en,
  }) async {
    L10n.setLocale(locale);
    addTearDown(() => L10n.setLocale(MemoLocale.en));
    SharedPreferences.setMockInitialValues({});
    final prefs = await SharedPreferences.getInstance();
    final api = _Api();
    final asked = <int>[];
    final sent = <String>[];
    tester.view.physicalSize = const Size(360, 700);
    tester.view.devicePixelRatio = 1;
    addTearDown(tester.view.reset);
    await tester.pumpWidget(ProviderScope(
      overrides: [
        apiClientProvider.overrideWithValue(api),
        prefsProvider.overrideWithValue(prefs),
        authGateProvider.overrideWith(
          (ref) => Stream.value(const AuthGateInfo(AuthGateState.ok)),
        ),
        activeChatIdProvider.overrideWith(_Chat.new),
        messagesProvider.overrideWith(() => _Messages(messages, asked, sent)),
        orchestraConfigProvider.overrideWith(() => _Orchestra(orchestra)),
        onlyThisComputerProvider.overrideWith(() => _OnlyHere(onlyHere)),
        activeProviderTypeProvider.overrideWith(_Active.new),
        chatTaskForProvider.overrideWith((ref, chatId) => null),
      ],
      child: const MaterialApp(
        home: Scaffold(
          body: Align(alignment: Alignment.bottomCenter, child: FailedAnswerCard()),
        ),
      ),
    ));
    await tester.pumpAndSettle();
    return (api, asked, sent);
  }

  testWidgets('asks the same question again with the model that is picked', (tester) async {
    final (api, asked, sent) = await pump(tester);
    expect(tester.takeException(), isNull);
    expect(find.text(L10n.t('failed_answer_title')), findsOneWidget);
    await tester.tap(button);
    await tester.pumpAndSettle();
    expect(find.text('Codex'), findsNothing, reason: 'an agent is not another model');
    await tester.tap(find.text('llama3'));
    await tester.pumpAndSettle();
    expect(api.switches, ['Ollama/llama3']);
    expect(asked, [1]);
    expect(sent, isEmpty);
  });

  // Asking again removes the answer from the chat, together with the steps and the
  // list of changed files of an agent, and nothing brings them back.
  const steps = [
    {'type': 'tool_result', 'tool': 'write_file', 'result': 'ok'},
    {'type': 'file_changes', 'turn_id': 't1', 'files': []},
  ];
  for (final (name, content, events) in [
    ('text', 'Half an answer.\n\n⚠️ The provider has a problem.', null),
    ('steps and changed files', '⚠️ The provider has a problem.', steps),
    ('steps, at the time limit', '⏱️ This answer reached its 20-minute time limit. Write "continue" to go on from here.', steps),
    ('only the time limit', '⏱️ This answer reached its 20-minute time limit. Write "continue" to go on from here.', null),
    ('only the time limit, in Turkish', '⏱️ Bu cevap 20 dakikalık süre sınırına ulaştı. Kaldığı yerden sürdürmek için "devam et" yaz.', null),
  ]) {
    testWidgets('an answer with work in it stays, and the picked model goes on: $name', (tester) async {
      final (api, asked, sent) = await pump(tester, messages: _answered(content, events: events));
      expect(find.text(L10n.t('failed_answer_cut_title')), findsOneWidget);
      expect(find.text(L10n.t('failed_answer_title')), findsNothing);
      expect(button, findsNothing);
      await tester.tap(goOn);
      await tester.pumpAndSettle();
      await tester.tap(find.text('llama3'));
      await tester.pumpAndSettle();
      expect(api.switches, ['Ollama/llama3']);
      expect(asked, isEmpty, reason: 'asking again would delete the work');
      expect(sent, ['continue']);
    });
  }

  testWidgets('goes on in the language of the person, on a narrow screen', (tester) async {
    final (_, _, sent) = await pump(tester,
        messages: _answered('Yarım.\n\n⚠️ Olmadı.'), locale: MemoLocale.tr);
    expect(tester.takeException(), isNull);
    await tester.tap(goOn);
    await tester.pumpAndSettle();
    await tester.tap(find.text('llama3'));
    await tester.pumpAndSettle();
    expect(sent, ['devam et']);
  });

  testWidgets('a model that never said a word is asked again, not gone on from', (tester) async {
    final (_, asked, sent) = await pump(tester,
        messages: _answered('⏱️ The request was stopped because the model sent nothing for 300 seconds.'));
    await tester.tap(button);
    await tester.pumpAndSettle();
    await tester.tap(find.text('llama3'));
    await tester.pumpAndSettle();
    expect(asked, [1]);
    expect(sent, isEmpty);
  });

  testWidgets('stays away after an answer the person stopped', (tester) async {
    await pump(tester, messages: _answered('Half an answer.\n\n${L10n.t('stream_stopped_marker')}', events: steps));
    expect(button, findsNothing);
    expect(goOn, findsNothing);
  });

  testWidgets('closing the list changes and sends nothing', (tester) async {
    final (api, asked, sent) = await pump(tester);
    await tester.tap(button);
    await tester.pumpAndSettle();
    await tester.tapAt(const Offset(5, 5));
    await tester.pumpAndSettle();
    expect(api.switches, isEmpty);
    expect(asked, isEmpty);
    expect(sent, isEmpty);
  });

  testWidgets('a question with a picture is asked again like any other', (tester) async {
    final (api, asked, _) = await pump(tester, messages: [
      const ChatMessage(role: 'user', content: 'what is this?', imagePath: '/x.png', timestamp: ''),
      _failed.last,
    ]);
    await tester.tap(button);
    await tester.pumpAndSettle();
    await tester.tap(find.text('llama3'));
    await tester.pumpAndSettle();
    expect(api.switches, hasLength(1));
    expect(asked, [1], reason: 'asking again takes the picture along');
  });

  testWidgets('with "Only on this computer" no cloud model is offered', (tester) async {
    await pump(tester, onlyHere: true);
    await tester.tap(button);
    await tester.pumpAndSettle();
    expect(find.text('llama3'), findsOneWidget);
    expect(find.text('big'), findsNothing);
  });

  testWidgets('stays away while Orchestra chooses the models', (tester) async {
    await pump(tester, orchestra: true);
    expect(button, findsNothing);
  });

  testWidgets('stays away after a good answer', (tester) async {
    await pump(tester, messages: const [
      ChatMessage(role: 'user', content: 'hello?', timestamp: ''),
      ChatMessage(role: 'assistant', content: 'Hi! ⚠️ is a warning sign.', timestamp: ''),
    ]);
    expect(button, findsNothing);
  });

  testWidgets('stays away when a good answer ends with a warning', (tester) async {
    await pump(tester, messages: const [
      ChatMessage(role: 'user', content: 'how do I empty a folder?', timestamp: ''),
      ChatMessage(role: 'assistant', content: 'Use rm.\n\n⚠️ **Warning:** this cannot be undone.', timestamp: ''),
    ]);
    expect(button, findsNothing);
  });
}
