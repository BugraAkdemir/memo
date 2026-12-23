import 'dart:io';
import 'dart:math' as math;

import 'package:flutter/material.dart';
import 'package:flutter_test/flutter_test.dart';

import 'package:memo_flutter/core/theme.dart';

/// Contrast ratio of two opaque colours as WCAG 2 defines it (1 to 21).
double contrast(Color a, Color b) {
  final la = a.computeLuminance(), lb = b.computeLuminance();
  return (math.max(la, lb) + 0.05) / (math.min(la, lb) + 0.05);
}

void main() {
  // Every colour the person can pick has to stay readable: text, accent and
  // status colours all appear as small text somewhere in the app.
  for (final palette in MemoPalette.values) {
    for (final brightness in Brightness.values) {
      test('${palette.name} ${brightness.name} is readable (WCAG AA)', () {
        // A non-classic design has the plain palette; the frosted one is below.
        final c = MemoTheme.resolve(
          Appearance(design: MemoDesign.studio, palette: palette),
          brightness,
        );
        final colours = {
          'textMain': c.textMain,
          'textSecondary': c.textSecondary,
          'textMuted': c.textMuted,
          'textDim': c.textDim,
          'accent': c.accent,
          'green': c.green,
          'red': c.red,
          'orange': c.orange,
          'brown': c.brown,
        };
        for (final surface in [c.bgApp, c.bgPanel, c.bgElement]) {
          colours.forEach((name, colour) {
            expect(contrast(colour, surface), greaterThanOrEqualTo(4.49),
                reason: '$name on $surface');
          });
        }
        expect(contrast(c.textInverse, c.accent), greaterThanOrEqualTo(4.49),
            reason: 'label of an accent-filled button');
        final selected = Color.alphaBlend(c.accent.withValues(alpha: 0.14), c.bgPanel);
        expect(contrast(c.textMain, selected), greaterThanOrEqualTo(7),
            reason: 'title of the selected chat');
      });
    }

    test('${palette.name} stays readable on the frosted light panels', () {
      final c = MemoTheme.resolve(Appearance(palette: palette), Brightness.light);
      expect(c.isGlass, isTrue);
      // The darkest thing a panel can sit on is the end of the gradient.
      final panel = Color.alphaBlend(c.bgPanel, c.backgroundGradient!.colors.last);
      for (final colour in [c.textMain, c.textMuted, c.textDim, c.accent, c.red]) {
        expect(contrast(colour, panel), greaterThanOrEqualTo(4.49));
      }
    });
  }

  // White reads on the dark accent of a light look only. In the dark looks the
  // accent is light: on Page, whose accent is nearly white, the labels of a
  // dozen buttons could not be seen. textInverse is the colour made for this.
  test('no filled button writes in fixed white', () {
    final filled = RegExp(r'(backgroundColor|selectedColor): MemoTheme\.(accent|red)\b(?!\.)');
    final white = RegExp(r'\bColors\.white\b');
    final bad = <String>[];
    for (final f in Directory('lib').listSync(recursive: true).whereType<File>()) {
      if (!f.path.endsWith('.dart')) continue;
      final lines = f.readAsLinesSync();
      for (var i = 0; i < lines.length; i++) {
        if (!filled.hasMatch(lines[i])) continue;
        for (var j = math.max(0, i - 10); j < math.min(lines.length, i + 14); j++) {
          if (white.hasMatch(lines[j])) bad.add('${f.path}:${j + 1}');
        }
      }
    }
    expect(bad.toSet(), isEmpty, reason: 'use MemoTheme.of(context).textInverse');
  });
}
