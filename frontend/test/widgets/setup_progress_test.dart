import 'package:flutter_test/flutter_test.dart';
import 'package:memo_flutter/widgets/setup/setup_progress.dart';

void main() {
  group('required steps', () {
    test(
      'a model connection is always required, nothing else is by default',
      () {
        const s = SetupSnapshot();
        expect(requiredSteps(s), [SetupStepId.model]);
        expect(canFinishSetup(s), isFalse);
        expect(missingRequiredSteps(s), [SetupStepId.model]);
      },
    );

    test('an API/subscription provider satisfies the model step', () {
      const s = SetupSnapshot(hasActiveProvider: true);
      expect(stepState(SetupStepId.model, s), SetupStepState.done);
      expect(canFinishSetup(s), isTrue);
    });

    test('a downloaded local chat model satisfies it too', () {
      const s = SetupSnapshot(localChatModels: 1);
      expect(stepState(SetupStepId.model, s), SetupStepState.done);
      expect(canFinishSetup(s), isTrue);
    });

    test('a chat model that is still downloading frees "next", not "start"', () {
      const s = SetupSnapshot(chatModelDownloading: true);
      expect(blocksNextStep(SetupStepId.model, s), isFalse);
      expect(canFinishSetup(s), isFalse);
      expect(blocksNextStep(SetupStepId.model, const SetupSnapshot()), isTrue);
    });

    test('Memo for a coding agent only needs no model', () {
      const s = SetupSnapshot(agentsOnly: true);
      expect(requiredSteps(s), isEmpty);
      expect(canFinishSetup(s), isTrue);
      expect(blocksNextStep(SetupStepId.model, s), isFalse);
      expect(stepState(SetupStepId.model, s), SetupStepState.optional);
      expect(
        summaryStateOf(SetupStepId.model, s, const {SetupStepId.model}),
        SetupSummaryState.skipped,
      );
    });

    test('an embedding model alone is not a chat model', () {
      const s = SetupSnapshot(hasEmbeddingModel: true);
      expect(canFinishSetup(s), isFalse);
    });
  });

  group('mail makes the reply model required', () {
    test('no mail account: the reply-model step does not apply', () {
      const s = SetupSnapshot(hasActiveProvider: true);
      expect(stepState(SetupStepId.mailModel, s), SetupStepState.notApplicable);
      expect(requiredSteps(s), isNot(contains(SetupStepId.mailModel)));
    });

    test('a connected account without a reply model blocks finishing', () {
      const s = SetupSnapshot(hasActiveProvider: true, mailAccounts: 1);
      expect(requiredSteps(s), contains(SetupStepId.mailModel));
      expect(stepState(SetupStepId.mailModel, s), SetupStepState.requiredTodo);
      expect(canFinishSetup(s), isFalse);
      expect(missingRequiredSteps(s), [SetupStepId.mailModel]);
    });

    test('nobody who could write replies: the setup can still be finished', () {
      const s = SetupSnapshot(
        localChatModels: 1,
        mailAccounts: 1,
        replyWriterAvailable: false,
      );
      expect(stepState(SetupStepId.mailModel, s), SetupStepState.optional);
      expect(visibleSteps(s), contains(SetupStepId.mailModel));
      expect(blocksNextStep(SetupStepId.mailModel, s), isFalse);
      expect(canFinishSetup(s), isTrue);
    });

    test('choosing the reply model unblocks it', () {
      const s = SetupSnapshot(
        hasActiveProvider: true,
        mailAccounts: 2,
        mailReplyModelSet: true,
      );
      expect(stepState(SetupStepId.mailModel, s), SetupStepState.done);
      expect(canFinishSetup(s), isTrue);
    });

    test('a reply model chosen earlier does not matter once mail is gone', () {
      const s = SetupSnapshot(
        hasActiveProvider: true,
        mailAccounts: 0,
        mailReplyModelSet: true,
      );
      expect(stepState(SetupStepId.mailModel, s), SetupStepState.notApplicable);
      expect(canFinishSetup(s), isTrue);
    });
  });

  group('optional steps never block', () {
    test('embedding and mail report done/optional but are never required', () {
      const none = SetupSnapshot(hasActiveProvider: true);
      expect(stepState(SetupStepId.embedding, none), SetupStepState.optional);
      expect(stepState(SetupStepId.mail, none), SetupStepState.optional);
      const some = SetupSnapshot(
        hasActiveProvider: true,
        hasEmbeddingModel: true,
        mailAccounts: 1,
        mailReplyModelSet: true,
      );
      expect(stepState(SetupStepId.embedding, some), SetupStepState.done);
      expect(stepState(SetupStepId.mail, some), SetupStepState.done);
      expect(canFinishSetup(none), isTrue);
    });
  });

  test('the step order matches the plan and ids are unique', () {
    expect(setupStepOrder, [
      SetupStepId.languageTheme,
      SetupStepId.model,
      SetupStepId.embedding,
      SetupStepId.persona,
      SetupStepId.mail,
      SetupStepId.mailModel,
      SetupStepId.decision,
      SetupStepId.memory,
      SetupStepId.voiceImage,
      SetupStepId.channels,
      SetupStepId.briefing,
      SetupStepId.permissions,
      SetupStepId.summary,
    ]);
    expect(setupStepOrder.toSet().length, setupStepOrder.length);
  });

  test('visible steps hide the reply-model step until mail is connected', () {
    const noMail = SetupSnapshot(hasActiveProvider: true);
    expect(visibleSteps(noMail), isNot(contains(SetupStepId.mailModel)));
    const mail = SetupSnapshot(hasActiveProvider: true, mailAccounts: 1);
    final steps = visibleSteps(mail);
    expect(steps, contains(SetupStepId.mailModel));
    expect(
      steps.indexOf(SetupStepId.mailModel),
      steps.indexOf(SetupStepId.mail) + 1,
      reason: 'the reply model is asked right after connecting mail',
    );
  });

  test(
    'the briefing step is optional, always shown and done once it is on',
    () {
      const off = SetupSnapshot(hasActiveProvider: true);
      const on = SetupSnapshot(hasActiveProvider: true, briefingOn: true);
      expect(visibleSteps(off), contains(SetupStepId.briefing));
      expect(requiredSteps(off), isNot(contains(SetupStepId.briefing)));
      expect(stepState(SetupStepId.briefing, off), SetupStepState.optional);
      expect(stepState(SetupStepId.briefing, on), SetupStepState.done);
      expect(
        canFinishSetup(off),
        isTrue,
        reason: 'a skipped briefing never blocks',
      );
      final order = visibleSteps(off);
      expect(
        order.indexOf(SetupStepId.briefing),
        order.indexOf(SetupStepId.channels) + 1,
        reason: 'asked right after WhatsApp and Telegram are connected',
      );
    },
  );

  group('the summary', () {
    const everything = {...SetupStepId.values};

    test('opening a page never counts as done where the app knows better', () {
      const s = SetupSnapshot(hasActiveProvider: true);
      for (final id in [
        SetupStepId.embedding,
        SetupStepId.mail,
        SetupStepId.briefing,
      ]) {
        expect(
          summaryStateOf(id, s, everything),
          SetupSummaryState.skipped,
          reason: id.name,
        );
      }
      expect(
        summaryStateOf(SetupStepId.voiceImage, s, everything),
        SetupSummaryState.reviewed,
      );
      expect(
        summaryStateOf(SetupStepId.voiceImage, s, const {}),
        SetupSummaryState.skipped,
      );
      expect(
        summaryStateOf(SetupStepId.languageTheme, s, const {}),
        SetupSummaryState.done,
      );
    });

    test('a download on its way is neither missing nor skipped', () {
      const s = SetupSnapshot(
        chatModelDownloading: true,
        embeddingDownloading: true,
      );
      for (final id in [SetupStepId.model, SetupStepId.embedding]) {
        expect(
          summaryStateOf(id, s, const {}),
          SetupSummaryState.downloading,
          reason: id.name,
        );
      }
      expect(
        summaryStateOf(SetupStepId.model, const SetupSnapshot(), const {}),
        SetupSummaryState.missing,
      );
    });
  });

  group('SetupDraft', () {
    test('keeps the page, what was looked at and the unfinished answers', () {
      final back = SetupDraft.decode(
        const SetupDraft(
          step: SetupStepId.voiceImage,
          visited: {SetupStepId.model, SetupStepId.persona},
          connection: setupAgents,
          name: 'Ada "L"',
          persona: 'custom',
          customPersona: 'be short\nplease',
        ).encode(),
      );
      expect(back.step, SetupStepId.voiceImage);
      expect(back.visited, {
        SetupStepId.languageTheme,
        SetupStepId.model,
        SetupStepId.persona,
      });
      expect(back.connection, setupAgents);
      expect(back.name, 'Ada "L"');
      expect(back.persona, 'custom');
      expect(back.customPersona, 'be short\nplease');
    });

    test('starts at the first page when it cannot be read', () {
      for (final raw in [
        null,
        '',
        'not json',
        '[1]',
        '{"step":"a page of the future","visited":[7,"gone"],"connection":"wire","name":3}',
      ]) {
        final draft = SetupDraft.decode(raw);
        expect(draft.step, SetupStepId.languageTheme, reason: '$raw');
        expect(draft.visited, {SetupStepId.languageTheme}, reason: '$raw');
        expect(draft.name, '', reason: '$raw');
        expect(draft.persona, isNull, reason: '$raw');
        expect(draft.connection, isNull, reason: '$raw');
      }
    });
  });
}
