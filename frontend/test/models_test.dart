import 'package:flutter_test/flutter_test.dart';

import 'package:memo_flutter/core/l10n.dart';
import 'package:memo_flutter/models/chat.dart';
import 'package:memo_flutter/models/curated_models.dart';
import 'package:memo_flutter/models/gpu_info.dart';
import 'package:memo_flutter/models/local_model.dart';
import 'package:memo_flutter/models/agent.dart';
import 'package:memo_flutter/models/whatsapp.dart';
import 'package:memo_flutter/models/token_usage.dart';
import 'package:memo_flutter/models/provider_config.dart';
import 'package:memo_flutter/models/orchestra_config.dart';
import 'package:memo_flutter/models/task_list.dart';
import 'package:memo_flutter/models/usage_stats.dart';

void main() {
  group('ChatTaskState.fold (v4.6.0 Faz D/E)', () {
    TaskChatEvent ev(String event, {String phase = '', int stepDone = 0, int stepTotal = 0, int itemDone = 0, int itemTotal = 0, String current = '', String kind = '', String text = '', int silentSec = 0}) =>
        TaskChatEvent(
          event: event, listId: 'L1', chatId: 'C1', phase: phase,
          stepDone: stepDone, stepTotal: stepTotal, itemDone: itemDone, itemTotal: itemTotal, current: current,
          kind: kind, text: text, silentSec: silentSec,
        );

    test('a snapshot seeds progress without adding to the recent feed', () {
      final s = ChatTaskState.fold(null, ev('snapshot', phase: 'executing', stepDone: 2, stepTotal: 5, itemTotal: 3));
      expect(s, isNotNull);
      expect(s!.running, true);
      expect(s.stepDone, 2);
      expect(s.stepTotal, 5);
      expect(s.recent, isEmpty);
    });

    test('subsequent events keep the last known counts and cap the feed at 4', () {
      ChatTaskState? s;
      s = ChatTaskState.fold(s, ev('snapshot', phase: 'executing', stepDone: 1, stepTotal: 5, itemTotal: 3));
      for (final e in ['step_done', 'step_done', 'item_done', 'step_done', 'subagent_spawned']) {
        s = ChatTaskState.fold(s, ev(e));
      }
      expect(s!.recent.length, 4);
      expect(s.recent.last, 'subagent_spawned');
      // A count-less event must not zero the seeded progress.
      expect(s.stepTotal, 5);
      expect(s.itemTotal, 3);
    });

    test('a finished event drops the card', () {
      final s0 = ChatTaskState.fold(null, ev('snapshot', phase: 'executing', stepTotal: 2));
      expect(ChatTaskState.fold(s0, ev('finished', phase: 'done')), isNull);
    });

    test('phase predicates', () {
      expect(ChatTaskState.fold(null, ev('paused', phase: 'paused'))!.paused, true);
      expect(ChatTaskState.fold(null, ev('awaiting_plan', phase: 'awaiting-plan-approval'))!.awaitingPlan, true);
    });

    test('activity events append to the log (not recent) and cap at 60', () {
      ChatTaskState? s;
      s = ChatTaskState.fold(s, ev('snapshot', phase: 'executing', stepTotal: 3));
      s = ChatTaskState.fold(s, ev('activity', kind: 'step_start', text: 'S1 · users kur'));
      s = ChatTaskState.fold(s, ev('activity', kind: 'tool', text: 'Dosya yazdı: signup.py'));
      expect(s!.log.length, 2);
      expect(s.log.first.kind, 'step_start');
      expect(s.log.last.text, 'Dosya yazdı: signup.py');
      expect(s.recent, isEmpty); // activity never enters recent
      for (var i = 0; i < 100; i++) {
        s = ChatTaskState.fold(s, ev('activity', kind: 'tool', text: 'x$i'));
      }
      expect(s!.log.length, 60);
      expect(s.log.last.text, 'x99');
    });

    // The threshold moved from 60s to 180s: the agent loop calls the model
    // non-streaming, so two minutes of silence while it writes a file is
    // ordinary, and flagging that as "maybe stuck" was the opposite of the
    // reassurance the label exists to give. Anything quieter than
    // stalledAfterSec but past workingAfterSec is "working", not stalled.
    test('working vs stalled thresholds', () {
      final quiet = ChatTaskState.fold(
          null, ev('snapshot', phase: 'executing', stepTotal: 2, silentSec: 75));
      expect(quiet!.stalled, false);
      expect(quiet.working, true);

      final long = ChatTaskState.fold(
          null, ev('snapshot', phase: 'executing', stepTotal: 2, silentSec: 200));
      expect(long!.stalled, true);
      expect(long.working, false);

      final busy = ChatTaskState.fold(
          null, ev('snapshot', phase: 'executing', stepTotal: 2, silentSec: 2));
      expect(busy!.stalled, false);
      expect(busy.working, false);

      final paused = ChatTaskState.fold(null, ev('snapshot', phase: 'paused', silentSec: 400));
      expect(paused!.stalled, false); // paused isn't "stalled"
      expect(paused.working, false);
    });
  });

  group('ChatMessage', () {
    test('fromJson parses all fields', () {
      final msg = ChatMessage.fromJson({
        'role': 'user',
        'content': 'hello',
        'thinking': 'hmm',
        'image_path': '/img.png',
        'file_path': '/doc.pdf',
        'timestamp': '12:34',
      });
      expect(msg.role, 'user');
      expect(msg.content, 'hello');
      expect(msg.thinking, 'hmm');
      expect(msg.imagePath, '/img.png');
      expect(msg.filePath, '/doc.pdf');
      expect(msg.timestamp, '12:34');
    });

    test('fileLabel is the name the person knows', () {
      ChatMessage of(Map<String, dynamic> extra) =>
          ChatMessage.fromJson({'role': 'user', 'content': '', ...extra});
      expect(of({'file_name': 'kira.pdf', 'file_path': '/data/1-kira.pdf'}).fileLabel, 'kira.pdf');
      // Older chats only have the temp file of the upload.
      expect(of({'file_path': '/tmp/memo_web_123_kira.pdf'}).fileLabel, 'kira.pdf');
      expect(of({'file_path': r'C:\Temp\notes.txt'}).fileLabel, 'notes.txt');
      expect(of(const {}).hasFile, isFalse);
    });

    test('fromJson handles null fields', () {
      final msg = ChatMessage.fromJson({'role': 'assistant', 'content': 'hi'});
      expect(msg.thinking, isNull);
      expect(msg.imagePath, isNull);
      expect(msg.filePath, isNull);
      expect(msg.timestamp, '');
    });

    test('toJson round-trips', () {
      final original = ChatMessage(
        role: 'user',
        content: 'test',
        thinking: 'thinking',
        imagePath: '/img.png',
        filePath: '/doc.pdf',
        timestamp: '12:34',
      );
      final json = original.toJson();
      final restored = ChatMessage.fromJson(json);
      expect(restored.role, original.role);
      expect(restored.content, original.content);
      expect(restored.thinking, original.thinking);
      expect(restored.imagePath, original.imagePath);
      expect(restored.filePath, original.filePath);
      expect(restored.timestamp, original.timestamp);
    });

    test('isUser and isAssistant computed correctly', () {
      final userMsg = ChatMessage(role: 'user', content: 'hi', timestamp: '12:00');
      expect(userMsg.isUser, true);
      expect(userMsg.isAssistant, false);

      final assistMsg = ChatMessage(role: 'assistant', content: 'hello', timestamp: '12:00');
      expect(assistMsg.isAssistant, true);
      expect(assistMsg.isUser, false);
    });

    test('hasImage and hasFile computed correctly', () {
      final withImg = ChatMessage(role: 'user', content: 'look', imagePath: '/img.png', timestamp: '12:00');
      expect(withImg.hasImage, true);
      expect(withImg.hasFile, false);

      final withFile = ChatMessage(role: 'user', content: 'here', filePath: '/doc.pdf', timestamp: '12:00');
      expect(withFile.hasFile, true);
      expect(withFile.hasImage, false);
    });

    test('hasThinking computed correctly', () {
      final withThinking = ChatMessage(role: 'assistant', content: 'answer', thinking: 'thought', timestamp: '12:00');
      expect(withThinking.hasThinking, true);

      final without = ChatMessage(role: 'assistant', content: 'answer', timestamp: '12:00');
      expect(without.hasThinking, false);
    });
  });

  group('StreamChunk', () {
    test('fromJson parses all fields', () {
      final chunk = StreamChunk.fromJson({
        'content': 'Hello',
        'finish_reason': 'stop',
        'thinking': 'hmm',
      });
      expect(chunk.content, 'Hello');
      expect(chunk.finishReason, 'stop');
      expect(chunk.thinking, 'hmm');
    });

    test('fromJson handles null fields', () {
      final chunk = StreamChunk.fromJson({});
      expect(chunk.content, '');
      expect(chunk.finishReason, isNull);
      expect(chunk.thinking, isNull);
    });
  });

  group('ChatSession', () {
    test('fromJson parses all fields', () {
      final session = ChatSession.fromJson({
        'id': 'abc123',
        'title': 'Test Chat',
        'created_at': '2024-01-01T00:00:00',
        'updated_at': '2024-01-02T00:00:00',
        'msg_count': 42,
        'project_path': '/home/project',
      });
      expect(session.id, 'abc123');
      expect(session.title, 'Test Chat');
      expect(session.createdAt, '2024-01-01T00:00:00');
      expect(session.updatedAt, '2024-01-02T00:00:00');
      expect(session.msgCount, 42);
      expect(session.projectPath, '/home/project');
      expect(session.isAgentChat, true);
    });

    test('fromJson handles defaults', () {
      final session = ChatSession.fromJson({'id': 'xyz'});
      expect(session.id, 'xyz');
      expect(session.title, 'New Chat');
      expect(session.createdAt, '');
      expect(session.updatedAt, '');
      expect(session.msgCount, 0);
      expect(session.isAgentChat, false);
    });

    test('a chat without a title is named in the language of the interface', () {
      final before = L10n.locale;
      addTearDown(() => L10n.setLocale(before));
      L10n.setLocale(MemoLocale.tr);
      String titleOf(String stored) => ChatSession.fromJson({'id': 'x', 'title': stored}).title;
      expect(titleOf('New Chat'), 'Yeni Sohbet');
      expect(titleOf('Agent Chat'), 'Ajan Sohbeti');
      expect(titleOf('Yazıcı'), 'Yazıcı');
      expect(ChatSearchHit.fromJson({'title': 'New Chat'}).title, 'Yeni Sohbet');
    });
  });

  group('AgentEvent', () {
    test('fromJson parses all fields', () {
      final event = AgentEvent.fromJson({
        'type': 'tool_executing',
        'request_id': 'req-1',
        'tool': 'search_files',
        'args': {'pattern': '*.dart'},
        'result': '3 files found',
        'error': null,
        'danger_level': 'safe',
        'duration_ms': 1500,
        'content': 'searching...',
        'preview': '*.dart',
      });
      expect(event.type, 'tool_executing');
      expect(event.requestId, 'req-1');
      expect(event.toolName, 'search_files');
      expect(event.args, {'pattern': '*.dart'});
      expect(event.result, '3 files found');
      expect(event.error, isNull);
      expect(event.dangerLevel, 'safe');
      expect(event.durationMs, 1500);
      expect(event.content, 'searching...');
      expect(event.preview, '*.dart');
    });

    test('fromJson handles minimal payload', () {
      final event = AgentEvent.fromJson({'type': 'tool_result'});
      expect(event.type, 'tool_result');
      expect(event.requestId, isNull);
      expect(event.toolName, isNull);
      expect(event.durationMs, isNull);
    });

    test('fromJson defaults type to unknown', () {
      final event = AgentEvent.fromJson({});
      expect(event.type, 'unknown');
    });

    test('toJson round-trips', () {
      final original = AgentEvent(
        type: 'tool_error',
        requestId: 'req-2',
        toolName: 'run_command',
        args: {'cmd': 'ls'},
        result: null,
        error: 'permission denied',
        dangerLevel: 'medium',
        durationMs: 500,
      );
      final json = original.toJson();
      final restored = AgentEvent.fromJson(json);
      expect(restored.type, original.type);
      expect(restored.requestId, original.requestId);
      expect(restored.toolName, original.toolName);
      expect(restored.error, original.error);
      expect(restored.durationMs, original.durationMs);
    });

    test('toJson omits null fields', () {
      final event = AgentEvent(type: 'final_response');
      final json = event.toJson();
      expect(json.containsKey('request_id'), false);
      expect(json.containsKey('tool'), false);
      expect(json.containsKey('error'), false);
    });
  });

  group('AgentPermission', () {
    test('fromJson parses all fields', () {
      final perm = AgentPermission.fromJson({
        'id': 'perm-1',
        'tool_name': 'run_command',
        'args_hash': 'a1b2c3',
        'policy': 'allow',
        'created_at': '2024-01-01',
        'updated_at': '2024-01-02',
      });
      expect(perm.id, 'perm-1');
      expect(perm.toolName, 'run_command');
      expect(perm.argsHash, 'a1b2c3');
      expect(perm.policy, 'allow');
      expect(perm.createdAt, '2024-01-01');
      expect(perm.updatedAt, '2024-01-02');
    });

    test('fromJson handles null fields', () {
      final perm = AgentPermission.fromJson({});
      expect(perm.id, '');
      expect(perm.toolName, '');
      expect(perm.policy, '');
    });

    test('toJson round-trips', () {
      final original = AgentPermission(
        id: 'perm-2',
        toolName: 'file_write',
        argsHash: 'd4e5f6',
        policy: 'deny',
        createdAt: '2024-01-01',
        updatedAt: '2024-01-02',
      );
      final json = original.toJson();
      final restored = AgentPermission.fromJson(json);
      expect(restored.id, original.id);
      expect(restored.toolName, original.toolName);
      expect(restored.policy, original.policy);
    });

    test('a rule about one command keeps the command and its project', () {
      final perm = AgentPermission.fromJson({
        'id': 'p',
        'tool_name': 'run_command',
        'policy': 'allow_forever',
        'command': 'go test ./...',
        'project': '/work/app',
      });
      expect(perm.command, 'go test ./...');
      expect(perm.project, '/work/app');
      expect(AgentPermission.fromJson(perm.toJson()).command, perm.command);
    });
  });

  group('WhatsAppMessage', () {
    test('fromJson parses all fields', () {
      final msg = WhatsAppMessage.fromJson({
        'id': 'wa-1',
        'chat_jid': '123@s.whatsapp.net',
        'sender_jid': '456@s.whatsapp.net',
        'sender_name': 'Alice',
        'text': 'Hello!',
        'timestamp': '2024-01-01T12:00:00.000Z',
        'from_me': false,
      });
      expect(msg.id, 'wa-1');
      expect(msg.chatJid, '123@s.whatsapp.net');
      expect(msg.senderName, 'Alice');
      expect(msg.text, 'Hello!');
      expect(msg.fromMe, false);
      expect(msg.timestamp.year, 2024);
    });

    test('fromJson handles null fields', () {
      final msg = WhatsAppMessage.fromJson({});
      expect(msg.id, '');
      expect(msg.text, '');
      expect(msg.fromMe, false);
    });

    test('fromJson with null timestamp falls back to now', () {
      final msg = WhatsAppMessage.fromJson({'id': 'wa-2'});
      expect(msg.timestamp, isA<DateTime>());
    });
  });

  group('WhatsAppChatSummary', () {
    test('fromJson parses all fields', () {
      final summary = WhatsAppChatSummary.fromJson({
        'jid': '123@s.whatsapp.net',
        'display_name': 'Alice',
        'last_message': 'Hi!',
        'last_time': '2024-01-01T12:00:00.000Z',
        'total_received': 5,
      });
      expect(summary.jid, '123@s.whatsapp.net');
      expect(summary.displayName, 'Alice');
      expect(summary.lastMessage, 'Hi!');
      expect(summary.totalReceived, 5);
    });

    test('fromJson handles null fields', () {
      final summary = WhatsAppChatSummary.fromJson({});
      expect(summary.jid, '');
      expect(summary.totalReceived, 0);
    });
  });

  group('WhatsAppStatus', () {
    test('fromJson parses all fields', () {
      final status = WhatsAppStatus.fromJson({
        'initialized': true,
        'connected': true,
        'logged_in': true,
        'reconnecting': false,
        'last_error': '',
        'qr_codes': ['qr1', 'qr2'],
      });
      expect(status.initialized, true);
      expect(status.connected, true);
      expect(status.loggedIn, true);
      expect(status.reconnecting, false);
      expect(status.qrCodes, ['qr1', 'qr2']);
    });

    test('fromJson handles null qr_codes', () {
      final status = WhatsAppStatus.fromJson({'qr_codes': null});
      expect(status.qrCodes, isEmpty);
    });

    test('fromJson handles non-list qr_codes', () {
      final status = WhatsAppStatus.fromJson({'qr_codes': 'not_a_list'});
      expect(status.qrCodes, isEmpty);
    });
  });

  group('TokenUsage', () {
    test('fromJson parses all fields', () {
      final usage = TokenUsage.fromJson({
        'input': 100,
        'output': 50,
        'budget': 128000,
      });
      expect(usage.input, 100);
      expect(usage.output, 50);
      expect(usage.total, 150);
      expect(usage.budget, 128000);
    });

    test('fromJson handles null fields', () {
      final usage = TokenUsage.fromJson({});
      expect(usage.input, 0);
      expect(usage.output, 0);
      expect(usage.total, 0);
    });

    test('fraction returns null when budget is zero', () {
      final usage = TokenUsage.fromJson({'input': 10, 'output': 5, 'budget': 0});
      expect(usage.fraction, isNull);
    });

    test('fraction clamps between 0 and 1', () {
      final usage = TokenUsage.fromJson({'input': 999999, 'output': 999999, 'budget': 100});
      expect(usage.fraction, 1.0);
    });

    test('fraction returns correct ratio', () {
      final usage = TokenUsage.fromJson({'input': 25, 'output': 25, 'budget': 100});
      expect(usage.fraction, 0.5);
    });
  });

  group('GPUInfo', () {
    test('fromJson parses all fields', () {
      final gpu = GPUInfo.fromJson({
        'type': 'nvidia',
        'name': 'RTX 4090',
        'vram_mb': 24576,
        'recommended_layers': 80,
        'description': 'NVIDIA Ada Lovelace',
        'ram_total_mb': 65536,
      });
      expect(gpu.type, 'nvidia');
      expect(gpu.name, 'RTX 4090');
      expect(gpu.vramMb, 24576);
      expect(gpu.recommendedLayers, 80);
      expect(gpu.hasGpu, true);
      expect(gpu.isNvidia, true);
      expect(gpu.isAmd, false);
    });

    test('fromJson defaults to CPU', () {
      final gpu = GPUInfo.fromJson({});
      expect(gpu.type, 'cpu');
      expect(gpu.hasGpu, false);
    });

    test('vramFormatted displays GB', () {
      final gpu = GPUInfo.fromJson({'vram_mb': 24576});
      expect(gpu.vramFormatted, contains('GB'));
    });

    test('vramFormatted displays MB under 1024', () {
      final gpu = GPUInfo.fromJson({'vram_mb': 512});
      expect(gpu.vramFormatted, '512 MB');
    });
  });

  group('recommendedChatModel', () {
    test('picks the largest model on a powerful GPU', () {
      final gpu = GPUInfo.fromJson({
        'type': 'nvidia',
        'vram_mb': 24576, // 24 GB
      });
      expect(recommendedChatModel(gpu).repoId, 'Qwen/Qwen3-14B-GGUF');
    });

    test('prefers a roomy-window model over Phi-3 4K on modest CPU-only hardware', () {
      // 4 GB RAM, no GPU. Phi-3 mini 4K used to win here as the largest good
      // fit, which put a 4k-window model with weak Turkish in front of people.
      final gpu = GPUInfo.fromJson({'ram_total_mb': 4096});
      final rec = recommendedChatModel(gpu);
      expect(rec.repoId, 'Qwen/Qwen3-1.7B-GGUF');
      expect(rec.contextTokens, greaterThanOrEqualTo(kRoomyContextTokens));
    });

    test('falls back to the smallest model when nothing fits well', () {
      final gpu = GPUInfo.fromJson({'ram_total_mb': 1024}); // 1 GB RAM, no GPU
      expect(recommendedChatModel(gpu).repoId, 'Qwen/Qwen3-1.7B-GGUF');
    });

    // Memory alone used to decide: 32 GB and no graphics card meant 14B at 3-4
    // tokens a second, and an 8 GB Mac was offered a 5 GB model as "fast".
    for (final (name, json, repo) in [
      ('8 GB, no graphics card', {'ram_total_mb': 8192}, 'Qwen/Qwen3-4B-GGUF'),
      ('16 GB, no graphics card', {'ram_total_mb': 16384}, 'Qwen/Qwen3-4B-GGUF'),
      ('32 GB, no graphics card', {'ram_total_mb': 32768}, 'Qwen/Qwen3-4B-GGUF'),
      (
        '32 GB with processor graphics',
        {'type': 'amd', 'vram_mb': 512, 'ram_total_mb': 32768},
        'Qwen/Qwen3-4B-GGUF',
      ),
      (
        '32 GB with a 4 GB card',
        {'type': 'nvidia', 'vram_mb': 4096, 'ram_total_mb': 32768},
        'Qwen/Qwen3-4B-GGUF',
      ),
      (
        '8 GB NVIDIA card',
        {'type': 'nvidia', 'vram_mb': 8192, 'ram_total_mb': 32768},
        'Qwen/Qwen3-8B-GGUF',
      ),
      (
        '8 GB Mac',
        {'type': 'metal', 'vram_mb': 8192, 'ram_total_mb': 8192},
        'Qwen/Qwen3-4B-GGUF',
      ),
      (
        '16 GB Mac',
        {'type': 'metal', 'vram_mb': 16384, 'ram_total_mb': 16384},
        'Qwen/Qwen3-8B-GGUF',
      ),
    ]) {
      test('$name: a model that is pleasant to use there', () {
        expect(recommendedChatModel(GPUInfo.fromJson(json)).repoId, repo);
      });
    }

    test('a big model stays on offer without a graphics card, marked as slow', () {
      final gpu = GPUInfo.fromJson({'ram_total_mb': 32768});
      final fit = hardwareFit(9001752960, gpu);
      expect(fit.level, FitLevel.ok);
      expect(fit.slow, isTrue);
      expect(fit.label, L10n.t('fit_cpu_slow'));
      expect(
        curatedForSystem(gpu).models.map((m) => m.repoId),
        contains('Qwen/Qwen3-14B-GGUF'),
      );
    });

    test('never recommends the specialist coder model as the default', () {
      for (final ram in [2048, 4096, 8192, 16384, 32768, 65536]) {
        final gpu = GPUInfo.fromJson({'ram_total_mb': ram});
        expect(recommendedChatModel(gpu).repoId, isNot(contains('Coder')), reason: '$ram MB');
      }
    });
  });

  group('localAnswersWell', () {
    // Below that the only pleasant model is the smallest one, a poor first
    // impression next to a free cloud key.
    for (final (name, json, well) in [
      ('4 GB, no graphics card', {'ram_total_mb': 4096}, false),
      ('8 GB, no graphics card', {'ram_total_mb': 8192}, true),
      ('8 GB Mac', {'type': 'metal', 'vram_mb': 8192, 'ram_total_mb': 8192}, true),
      ('8 GB NVIDIA card', {'type': 'nvidia', 'vram_mb': 8192, 'ram_total_mb': 32768}, true),
    ]) {
      test('$name: $well', () {
        expect(localAnswersWell(GPUInfo.fromJson(json)), well);
      });
    }

    test('downloadMinutes rounds up', () {
      expect(downloadMinutes(2497280256), 7);
      expect(downloadMinutes(1000), 1);
    });
  });

  group('curatedForSystem', () {
    test('unknown hardware keeps the full list and marks nothing', () {
      final sys = curatedForSystem(const GPUInfo());
      expect(sys.recommended, isNull);
      expect(sys.models.length, curatedModels.length);
    });

    test('shows only what fits, recommended first, memory model kept', () {
      final gpu = GPUInfo.fromJson({'ram_total_mb': 8192}); // 8 GB, no GPU
      final sys = curatedForSystem(gpu);
      expect(sys.recommended, isNotNull);
      expect(sys.models.first, sys.recommended);
      expect(sys.models.where((m) => m.kind == ModelKind.memory), isNotEmpty);
      for (final m in sys.models) {
        if (m == sys.recommended || m.kind == ModelKind.memory) continue;
        expect(hardwareFit(m.approxBytes, gpu).level, isNot(FitLevel.warn), reason: m.repoId);
      }
      expect(sys.models.map((m) => m.repoId), isNot(contains('Qwen/Qwen3-14B-GGUF')));
    });

    test('a weak machine still gets one chat suggestion', () {
      final sys = curatedForSystem(GPUInfo.fromJson({'ram_total_mb': 1024}));
      expect(sys.models.where((m) => m.kind == ModelKind.chat), isNotEmpty);
    });

    test('every curated repo is an official creator repo', () {
      const official = {'Qwen', 'microsoft', 'openbmb', 'nomic-ai'};
      for (final m in curatedModels) {
        expect(official, contains(m.repoId.split('/').first), reason: m.repoId);
      }
    });
  });

  group('recommendedMemoryModel', () {
    test('is always the Nomic embedding model', () {
      expect(recommendedMemoryModel.repoId, 'nomic-ai/nomic-embed-text-v1.5-GGUF');
      expect(recommendedMemoryModel.kind, ModelKind.memory);
    });
  });

  group('ServerStatus', () {
    test('fromJson parses all fields', () {
      final status = ServerStatus.fromJson({
        'running': true,
        'model_path': '/models/llama.gguf',
        'model_name': 'llama3',
        'port': 8080,
        'pid': 12345,
        'gpu': {'type': 'nvidia', 'name': 'RTX 4090', 'vram_mb': 24576, 'recommended_layers': 80, 'description': '', 'ram_total_mb': 0},
      });
      expect(status.running, true);
      expect(status.modelPath, '/models/llama.gguf');
      expect(status.modelName, 'llama3');
      expect(status.port, 8080);
      expect(status.pid, 12345);
      expect(status.gpu.isNvidia, true);
    });

    test('fromJson handles missing gpu', () {
      final status = ServerStatus.fromJson({'running': false});
      expect(status.running, false);
      expect(status.gpu.type, 'cpu');
    });
  });

  group('MemorySearchResult', () {
    test('text is what the person said, not the stored transcript', () {
      String text(String content, [String said = '']) =>
          MemorySearchResult.fromJson({
            'content': content,
            'user_msg': said,
          }).text;
      expect(text('[2026-01-01T00:00:00Z] User: hi\nAssistant: hello'), 'hi');
      expect(text('[2026-01-01T00:00:00Z] User: hi'), 'hi');
      expect(text('User likes tea'), 'User likes tea');
      expect(text('[t] User: x', 'typed'), 'typed');
    });

    test('fromJson parses all fields', () {
      final result = MemorySearchResult.fromJson({
        'id': 'mem-1',
        'content': 'Some memory content',
        'similarity': 0.85,
        'timestamp': '2024-01-01',
        'user_msg': 'What is this?',
        'assist_msg': 'This is that',
        'match_type': 'vec',
        'importance': 5,
        'source': 'conversation',
        'tags': 'important',
        'retrieve_count': 10,
      });
      expect(result.id, 'mem-1');
      expect(result.similarity, 0.85);
      expect(result.importance, 5);
      expect(result.retrieveCount, 10);
    });
  });

  group('MemoryStats', () {
    test('fromJson parses all fields', () {
      final stats = MemoryStats.fromJson({
        'count': 100,
        'explicit_count': 10,
        'added_this_week': 5,
        'pending_deletion': 2,
        'top_retrieved': [
          {'id': 'mem-1', 'content': 'test', 'similarity': 0.9, 'timestamp': '', 'user_msg': '', 'assist_msg': '', 'match_type': 'vec'},
        ],
      });
      expect(stats.count, 100);
      expect(stats.explicitCount, 10);
      expect(stats.topRetrieved.length, 1);
      expect(stats.topRetrieved.first.id, 'mem-1');
    });

    test('fromJson handles missing top_retrieved', () {
      final stats = MemoryStats.fromJson({'count': 0});
      expect(stats.topRetrieved, isEmpty);
    });
  });

  group('LocalModel', () {
    test('fromJson parses all fields', () {
      final model = LocalModel.fromJson({
        'repo_id': 'meta/llama3',
        'filename': 'llama3-8b.gguf',
        'size': 8000000000,
        'path': '/models/llama3-8b.gguf',
        'is_embedding': false,
        'mmproj_path': 'mmproj-model.gguf',
        'supports_tools': true,
        'supports_vision': false,
        'supports_code': true,
        'tags': ['chat', 'instruct'],
        'max_context': 131072,
      });
      expect(model.repoId, 'meta/llama3');
      expect(model.filename, 'llama3-8b.gguf');
      expect(model.size, 8000000000);
      expect(model.path, '/models/llama3-8b.gguf');
      expect(model.isEmbedding, false);
      expect(model.isVision, true);
      expect(model.supportsTools, true);
      expect(model.tags, ['chat', 'instruct']);
      expect(model.maxContext, 131072);
    });

    test('fromJson defaults maxContext to 0 when absent (unknown)', () {
      final model = LocalModel.fromJson({
        'repo_id': 'meta/llama3',
        'filename': 'llama3-8b.gguf',
        'size': 8000000000,
        'path': '/models/llama3-8b.gguf',
        'is_embedding': false,
      });
      expect(model.maxContext, 0);
    });

    test('sizeFormatted formats GB', () {
      final model = LocalModel(
        repoId: 'test/m', filename: 'm.gguf', size: 5000000000, path: '/m.gguf', isEmbedding: false,
      );
      expect(model.sizeFormatted, contains('GB'));
    });

    test('sizeFormatted formats MB', () {
      final model = LocalModel(
        repoId: 'test/m', filename: 'm.gguf', size: 5000000, path: '/m.gguf', isEmbedding: false,
      );
      expect(model.sizeFormatted, contains('MB'));
    });
  });

  group('HFModelResult', () {
    test('fromJson parses all fields', () {
      final result = HFModelResult.fromJson({
        'id': 'meta/llama3',
        'author': 'meta',
        'downloads': 1000000,
        'likes': 5000,
        'tags': ['text-generation', 'function-calling', 'code'],
        'lastModified': '2024-01-01',
      });
      expect(result.id, 'meta/llama3');
      expect(result.author, 'meta');
      expect(result.downloads, 1000000);
      expect(result.likes, 5000);
      expect(result.tags, contains('function-calling'));
      expect(result.supportsTools, true);
      expect(result.supportsCode, true);
      expect(result.supportsVision, false);
    });
  });

  group('GGUFFile', () {
    test('fromJson parses fields', () {
      final file = GGUFFile.fromJson({'filename': 'q4_0.gguf', 'size': 4000000000});
      expect(file.filename, 'q4_0.gguf');
      expect(file.size, 4000000000);
    });

    test('sizeFormatted formats correctly', () {
      final file = GGUFFile.fromJson({'filename': 'm.gguf', 'size': 4000000000});
      expect(file.sizeFormatted, contains('GB'));
    });

    test('the recommended file is a model Memo can really download', () {
      GGUFFile f(String name, {int parts = 1}) =>
          GGUFFile(filename: name, size: 1, parts: parts);
      // The vision add-on is no model.
      expect(
        pickRecommendedFile([f('mmproj-F16.gguf'), f('m-Q8_0.gguf')])?.filename,
        'm-Q8_0.gguf',
      );
      // A model in several parts counts like any other.
      expect(
        pickRecommendedFile([
          f('m-Q3_K_M.gguf'),
          f('m-Q4_K_M-00001-of-00002.gguf', parts: 2),
        ])?.parts,
        2,
      );
      // One file wins over several of the same quality.
      expect(
        pickRecommendedFile([
          f('a/m-Q4_K_M-00001-of-00002.gguf', parts: 2),
          f('m-Q4_K_M.gguf'),
        ])?.filename,
        'm-Q4_K_M.gguf',
      );
      // An older backend lists the parts one by one; none of them is a model.
      expect(pickRecommendedFile([f('m-Q4_K_M-00001-of-00002.gguf')]), isNull);
      expect(pickRecommendedFile([]), isNull);
    });
  });

  group('DownloadProgress', () {
    test('fromJson parses all fields', () {
      final prog = DownloadProgress.fromJson({
        'active': true,
        'repo_id': 'meta/llama3',
        'filename': 'q4_0.gguf',
        'total_bytes': 4000000000,
        'downloaded': 2000000000,
        'percent': 50.0,
        'speed': '50 MB/s',
      });
      expect(prog.active, true);
      expect(prog.repoId, 'meta/llama3');
      expect(prog.percent, 50.0);
      expect(prog.speed, '50 MB/s');
    });

    test('a failed download stays listed but does not run', () {
      final failed = DownloadProgress.fromJson(
          {'active': true, 'error': 'No internet', 'kind': 'import'});
      expect(failed.failed, true);
      expect(failed.running, false);
      expect(failed.isImport, true);
      expect(DownloadProgress.fromJson({'active': true}).running, true);
    });

    test('knows a chat model from the memory model and picture components', () {
      bool chat(String repo, String file) =>
          DownloadProgress(repoId: repo, filename: file).isChatModel;
      expect(chat('Qwen/Qwen3-4B-GGUF', 'Qwen3-4B-Q4_K_M.gguf'), true);
      expect(chat('nomic-ai/nomic-embed-text-v1.5-GGUF', 'nomic-embed-text-v1.5.Q8_0.gguf'), false);
      expect(chat('Qwen/Qwen3-4B-GGUF', 'mmproj-F16.gguf'), false);
    });

    test('fromJson defaults to inactive', () {
      final prog = DownloadProgress.fromJson({});
      expect(prog.active, false);
      expect(prog.percent, 0);
    });
  });

  group('ProviderConfig', () {
    test('fromJson parses all fields', () {
      final config = ProviderConfig.fromJson({
        'type': 'openai',
        'name': 'My OpenAI',
        'api_key': 'sk-xxx',
        'base_url': 'https://api.openai.com/v1',
        'model': 'gpt-4o',
        'enabled': true,
        'priority': 1,
        'temperature': 0.5,
        'top_p': 0.8,
        'max_tokens': 4096,
        'context_tokens': 128000,
        'connected': true,
        'error': null,
      });
      expect(config.type, 'openai');
      expect(config.name, 'My OpenAI');
      expect(config.apiKey, 'sk-xxx');
      expect(config.model, 'gpt-4o');
      expect(config.enabled, true);
      expect(config.priority, 1);
      expect(config.temperature, 0.5);
      expect(config.connected, true);
    });

    test('fromJson handles null fields', () {
      final config = ProviderConfig.fromJson({});
      expect(config.type, '');
      expect(config.name, '');
      expect(config.enabled, false);
      expect(config.priority, 0);
      expect(config.temperature, 0.7);
    });

    test('toJson round-trips', () {
      final original = ProviderConfig(
        type: 'claude',
        name: 'My Claude',
        apiKey: 'sk-ant-xxx',
        model: 'claude-sonnet-4-20250514',
        enabled: true,
        priority: 2,
        temperature: 0.3,
      );
      final json = original.toJson();
      final restored = ProviderConfig.fromJson(json);
      expect(restored.type, original.type);
      expect(restored.name, original.name);
      expect(restored.priority, original.priority);
    });

    test('copyWith overrides selected fields', () {
      final original = ProviderConfig(type: 'openai', name: 'Original', model: 'gpt-4');
      final copy = original.copyWith(name: 'Updated', temperature: 0.1);
      expect(copy.name, 'Updated');
      expect(copy.temperature, 0.1);
      expect(copy.type, 'openai');
    });
  });

  group('ProviderDefaults', () {
    test('defaultModels contains all providers', () {
      // Filled in from the vendor's own list once the key is known.
      expect(ProviderDefaults.defaultModels, containsPair('openai', ''));
      expect(ProviderDefaults.defaultModels, containsPair('claude', 'claude-sonnet-5-6'));
      expect(ProviderDefaults.defaultModels, containsPair('ollama', 'llama3'));
    });

    test('every API offers its model list, agents and web chats have none', () {
      for (final type in ['openai', 'gemini', 'claude', 'groq', 'grok', 'ollama', 'openrouter', 'custom']) {
        expect(ProviderDefaults.hasModelBrowser(type), true, reason: type);
      }
      expect(ProviderDefaults.hasModelBrowser('codex-cli'), false);
      expect(ProviderDefaults.hasModelBrowser('web-claude'), false);
    });

    test('typeFromKey recognises only keys whose look is unambiguous', () {
      expect(ProviderDefaults.typeFromKey('sk-ant-api03-x'), 'claude');
      expect(ProviderDefaults.typeFromKey('sk-or-v1-x'), 'openrouter');
      expect(ProviderDefaults.typeFromKey('sk-proj-x'), 'openai');
      expect(ProviderDefaults.typeFromKey('gsk_x'), 'groq');
      expect(ProviderDefaults.typeFromKey('xai-x'), 'grok');
      expect(ProviderDefaults.typeFromKey('AIzaSyX'), 'gemini');
      expect(ProviderDefaults.typeFromKey('sk-abcdef'), isNull);
      expect(ProviderDefaults.typeFromKey(''), isNull);
    });

    // OpenCode Zen's "-free" models refuse every client but OpenCode's own app.
    test('OpenCode Zen is not offered as a free start', () {
      expect(ProviderDefaults.hasFreeModelCatalog('opencode-zen'), false);
      expect(ProviderDefaults.hasGenuineFreeTier('opencode-zen'), false);
      expect(ProviderDefaults.hasFreeModelCatalog('openrouter'), true);
    });

    test('needsApiKey returns correct values', () {
      expect(ProviderDefaults.needsApiKey('openai'), true);
      expect(ProviderDefaults.needsApiKey('ollama'), false);
      expect(ProviderDefaults.needsApiKey('custom'), false);
      expect(ProviderDefaults.needsApiKey('custom-anthropic'), false);
    });

    // custom-anthropic (any endpoint speaking Anthropic's own Messages API
    // wire format, e.g. the user's own proxy) needs the same "no default
    // endpoint" treatment as custom (OpenAI-compatible) — both must show
    // the Base URL field and reject a missing one the same way.
    test('needsBaseUrl returns true for both custom provider types', () {
      expect(ProviderDefaults.needsBaseUrl('custom'), true);
      expect(ProviderDefaults.needsBaseUrl('custom-anthropic'), true);
      expect(ProviderDefaults.needsBaseUrl('openai'), false);
      expect(ProviderDefaults.needsBaseUrl('claude'), false);
    });

    test('displayNames has an entry for custom-anthropic', () {
      expect(ProviderDefaults.displayNames['custom-anthropic'], isNotNull);
      expect(ProviderDefaults.displayNames['custom-anthropic'], isNot(equals('custom-anthropic')));
    });
  });

  group('OrchestraConfig', () {
    test('fromJson parses all fields', () {
      final config = OrchestraConfig.fromJson({
        'enabled': true,
        'chief_type': 'claude',
        'chief_model': 'claude-sonnet-4-20250514',
        'roles': [
          {'role': 'planner', 'enabled': true, 'model_type': 'claude', 'model_name': 'claude-sonnet-4-20250514', 'system_prompt': 'Plan'},
        ],
      });
      expect(config.enabled, true);
      expect(config.chiefType, 'claude');
      expect(config.roles.length, 1);
      expect(config.roles.first.role, 'planner');
    });

    test('toJson round-trips', () {
      final original = OrchestraConfig(
        enabled: true,
        chiefType: 'openai',
        chiefModel: 'gpt-4o',
        roles: [RoleConfig(role: 'coder', enabled: true, modelType: 'openai', modelName: 'gpt-4o')],
      );
      final json = original.toJson();
      final restored = OrchestraConfig.fromJson(json);
      expect(restored.enabled, original.enabled);
      expect(restored.roles.length, original.roles.length);
    });

    test('copyWith overrides selected fields', () {
      final original = OrchestraConfig(enabled: false);
      final copy = original.copyWith(enabled: true);
      expect(copy.enabled, true);
    });
  });

  group('RoleConfig', () {
    test('fromJson parses all fields', () {
      final role = RoleConfig.fromJson({
        'role': 'planner',
        'enabled': true,
        'model_type': 'claude',
        'model_name': 'claude-sonnet-4-20250514',
        'system_prompt': 'You are a planner.',
      });
      expect(role.role, 'planner');
      expect(role.enabled, true);
      expect(role.modelType, 'claude');
      expect(role.systemPrompt, 'You are a planner.');
    });

    test('toJson round-trips', () {
      final original = RoleConfig(role: 'coder', enabled: true, modelType: 'openai', modelName: 'gpt-4o');
      final json = original.toJson();
      final restored = RoleConfig.fromJson(json);
      expect(restored.role, original.role);
      expect(restored.modelName, original.modelName);
    });

    test('copyWith overrides fields', () {
      final original = RoleConfig(role: 'dev', enabled: false);
      final copy = original.copyWith(enabled: true, modelName: 'gpt-4');
      expect(copy.enabled, true);
      expect(copy.modelName, 'gpt-4');
      expect(copy.role, 'dev');
    });
  });

  group('OrchestraDefaults', () {
    test('iconForRole returns icon for each role', () {
      expect(OrchestraDefaults.iconForRole('planner'), isNotEmpty);
      expect(OrchestraDefaults.iconForRole('frontend'), isNotEmpty);
      expect(OrchestraDefaults.iconForRole('unknown'), isNotEmpty);
    });

    test('labelForRole returns label for known roles', () {
      expect(OrchestraDefaults.labelForRole('planner'), 'Planner');
      expect(OrchestraDefaults.labelForRole('unknown'), 'unknown');
    });
  });

  group('UsageStatsSummary prompt-cache split', () {
    test('parses the cache fields the backend now sends', () {
      final s = UsageStatsSummary.fromJson(const {
        'total_requests': 3,
        'total_prompt_tokens': 20000,
        'total_completion_tokens': 500,
        'total_cached_prompt_tokens': 15000,
        'total_cache_write_tokens': 2000,
        'model_breakdown': [
          {
            'model': 'claude-opus',
            'requests': 3,
            'prompt_tokens': 20000,
            'completion_tokens': 500,
            'cached_prompt_tokens': 15000,
            'cache_write_tokens': 2000,
          },
        ],
        'category_breakdown': [
          {
            'category': 'agent',
            'requests': 3,
            'prompt_tokens': 20000,
            'completion_tokens': 500,
            'cached_prompt_tokens': 15000,
            'cache_write_tokens': 2000,
          },
        ],
        'daily': [
          {
            'date': '2026-09-27',
            'prompt_tokens': 20000,
            'completion_tokens': 500,
            'cached_prompt_tokens': 15000,
            'cache_write_tokens': 2000,
            'requests': 3,
          },
        ],
      });
      expect(s.totalCachedPromptTokens, 15000);
      expect(s.totalCacheWriteTokens, 2000);
      expect(s.freshPromptTokens, 3000);
      expect(s.hasCacheReporting, true);
      expect(s.cacheHitRatio, closeTo(0.75, 0.0001));
      expect(s.modelBreakdown.first.cachedPromptTokens, 15000);
      expect(s.modelBreakdown.first.freshPromptTokens, 3000);
      expect(s.categoryBreakdown.first.cacheWriteTokens, 2000);
      expect(s.daily.first.cachedPromptTokens, 15000);
    });

    test('an older backend that omits the fields reads as not-reported, not zero-hit', () {
      final s = UsageStatsSummary.fromJson(const {
        'total_requests': 2,
        'total_prompt_tokens': 5000,
        'total_completion_tokens': 200,
        'model_breakdown': [
          {'model': 'llama-3-8b', 'requests': 2, 'prompt_tokens': 5000, 'completion_tokens': 200},
        ],
      });
      // hasCacheReporting is what the UI branches on: false means "say
      // nothing was reported", which is the only honest reading when a
      // provider (or an older backend) sends no figure at all.
      expect(s.hasCacheReporting, false);
      expect(s.totalCachedPromptTokens, 0);
      expect(s.freshPromptTokens, 5000);
      expect(s.modelBreakdown.first.freshPromptTokens, 5000);
    });

    test('a contradictory split never renders a negative full-price count', () {
      // The backend clamps each provider's report, but a mixed aggregate
      // (cache figures recorded against rows whose prompt totals predate
      // them) could still add up past the total. Clamp, do not go negative.
      expect(cacheSplit(100, 90, 90), 0);
      expect(cacheSplit(0, 0, 0), 0);
      expect(cacheSplit(500, 100, 50), 350);
    });

    test('cacheHitRatio is zero rather than NaN when nothing was sent', () {
      const s = UsageStatsSummary();
      expect(s.cacheHitRatio, 0);
      expect(s.freshPromptTokens, 0);
    });
  });
}
