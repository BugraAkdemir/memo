import 'dart:async';
import 'dart:typed_data';

import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:memo_flutter/core/api_client.dart';
import 'package:memo_flutter/core/live_mode_controller.dart';
import 'package:memo_flutter/core/wav_player.dart';
import 'package:memo_flutter/models/chat.dart';
import 'package:memo_flutter/providers/chat_provider.dart';
import 'package:memo_flutter/providers/voice_mode_provider.dart';

class _Api extends MemoApiClient {
  _Api() : super(baseUrl: 'http://fixture.invalid');

  @override
  Future<Uint8List> synthesizeSpeech(String text) async => Uint8List(44);

  @override
  Future<Uint8List> getTTSFiller() async => throw Exception('no voice');
}

/// Plays until it is stopped.
class _Player extends WavPlayer {
  int plays = 0;
  Completer<void>? _playing;

  bool get playing => _playing != null;

  @override
  Future<void> play(Uint8List wavBytes, {double volume = 1.0}) {
    plays++;
    final done = _playing = Completer<void>();
    return done.future;
  }

  @override
  void stop() {
    _playing?.complete();
    _playing = null;
  }

  @override
  void dispose() {}
}

class _Mic extends LiveModeController {
  _Mic(super.api);

  final heard = StreamController<String>.broadcast(sync: true);
  final stopping = Completer<void>();

  @override
  Stream<String> get onTranscript => heard.stream;

  @override
  Future<void> start() async {}

  /// Closing the microphone takes its time.
  @override
  Future<void> stop() => stopping.future;
}

ChatMessage _message(String role, String content) =>
    ChatMessage(role: role, content: content, timestamp: '');

class _Messages extends MessagesNotifier {
  final answer = Completer<String>();
  int sent = 0;

  @override
  Future<List<ChatMessage>> build() async => const [];

  @override
  Future<bool> sendMessage(String message) async {
    sent++;
    final text = await answer.future;
    state = AsyncData([_message('user', message), _message('assistant', text)]);
    return true;
  }
}

void main() {
  late _Player player;
  late _Mic mic;
  late _Messages messages;
  late ProviderContainer container;

  Future<void> settle() => Future<void>.delayed(const Duration(milliseconds: 5));
  VoiceModeNotifier voice() => container.read(voiceModeProvider.notifier);
  VoiceModeState state() => container.read(voiceModeProvider);

  setUp(() async {
    player = _Player();
    messages = _Messages();
    container = ProviderContainer(
      overrides: [
        apiClientProvider.overrideWithValue(_Api()),
        messagesProvider.overrideWith(() => messages),
        voiceModeProvider.overrideWith(
          (ref) => VoiceModeNotifier(
            ref,
            player: player,
            fillerPlayer: _Player(),
            newController: (api) => mic = _Mic(api),
          ),
        ),
      ],
    );
    addTearDown(container.dispose);
    await container.read(messagesProvider.future);
    await voice().toggle();
    expect(state(), VoiceModeState.listening);
  });

  test('switching off while Memo speaks is silence at once', () async {
    mic.heard.add('tell me a story');
    messages.answer.complete('Once upon a time');
    await settle();
    expect(state(), VoiceModeState.speaking);
    expect(player.playing, isTrue);

    final off = voice().toggle();
    // Not after the microphone has closed, which may take a while.
    expect(player.playing, isFalse);
    expect(state(), VoiceModeState.idle);
    mic.stopping.complete();
    await off;
    await settle();
    expect(state(), VoiceModeState.idle);
  });

  test('an answer that arrives after switching off is not read aloud', () async {
    mic.heard.add('tell me a story');
    await settle();
    expect(state(), VoiceModeState.thinking);
    mic.stopping.complete();
    await voice().toggle();

    messages.answer.complete('Once upon a time');
    await settle();
    expect(player.plays, 0);
    expect(state(), VoiceModeState.idle);
  });

  test('the last words, understood too late, do not start anything', () async {
    final off = voice().toggle();
    mic.heard.add('never mind');
    mic.stopping.complete();
    await off;
    await settle();
    expect(messages.sent, 0);
    expect(state(), VoiceModeState.idle);
  });
}
