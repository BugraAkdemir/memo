import 'dart:async';

import 'package:flutter/material.dart';
import 'package:flutter_markdown_plus/flutter_markdown_plus.dart';
import 'package:markdown/markdown.dart' as md;

import '../core/clipboard_copy.dart';
import '../core/l10n.dart';
import '../core/theme.dart';

/// Renders fenced code in chat messages as a [CodeBlock]. Register it for the
/// `pre` tag: `MarkdownBody(builders: {'pre': CodeBlockBuilder()})`. The frame
/// around it still comes from the style sheet's `codeblockDecoration`.
class CodeBlockBuilder extends MarkdownElementBuilder {
  @override
  Widget? visitElementAfterWithContext(
    BuildContext context,
    md.Element element,
    TextStyle? preferredStyle,
    TextStyle? parentStyle,
  ) {
    // "```python" arrives as <pre><code class="language-python">.
    var language = '';
    final inner = element.children?.firstOrNull;
    if (inner is md.Element) {
      final cssClass = inner.attributes['class'] ?? '';
      if (cssClass.startsWith('language-')) {
        language = cssClass.substring('language-'.length);
      }
    }
    return CodeBlock(code: element.textContent.trimRight(), language: language);
  }
}

/// A block of code: the language and a copy button on top, the code in the
/// monospace font below, scrolling sideways instead of wrapping.
class CodeBlock extends StatefulWidget {
  const CodeBlock({super.key, required this.code, this.language = ''});

  final String code;
  final String language;

  @override
  State<CodeBlock> createState() => _CodeBlockState();
}

class _CodeBlockState extends State<CodeBlock> {
  final _scroll = ScrollController();
  Timer? _resetTimer;
  bool _copied = false;

  @override
  void dispose() {
    _resetTimer?.cancel();
    _scroll.dispose();
    super.dispose();
  }

  Future<void> _copy() async {
    final ok = await copyToClipboard(widget.code);
    if (!mounted) return;
    if (!ok) {
      ScaffoldMessenger.of(context)
          .showSnackBar(SnackBar(content: Text(L10n.t('copy_failed'))));
      return;
    }
    setState(() => _copied = true);
    _resetTimer?.cancel();
    _resetTimer = Timer(const Duration(seconds: 2), () {
      if (mounted) setState(() => _copied = false);
    });
  }

  @override
  Widget build(BuildContext context) {
    final c = MemoTheme.of(context);
    // From the theme, so the button keeps the app's font: a button's textStyle
    // replaces the inherited one instead of merging with it.
    final small = (Theme.of(context).textTheme.labelSmall ?? const TextStyle())
        .copyWith(fontSize: 11, color: c.textDim);
    return Column(
      crossAxisAlignment: CrossAxisAlignment.stretch,
      mainAxisSize: MainAxisSize.min,
      children: [
        Container(
          padding: const EdgeInsets.only(left: 14, right: 4),
          decoration: BoxDecoration(
            border: Border(bottom: BorderSide(color: c.borderSoft)),
          ),
          child: Row(
            children: [
              Expanded(
                child: Text(
                  widget.language.isEmpty ? L10n.t('code_block') : widget.language,
                  style: small.copyWith(fontFamily: MemoTheme.monoFont),
                  maxLines: 1,
                  overflow: TextOverflow.ellipsis,
                ),
              ),
              TextButton.icon(
                key: const Key('code_block_copy'),
                onPressed: _copy,
                style: TextButton.styleFrom(
                  foregroundColor: _copied ? MemoTheme.green : c.textMuted,
                  padding: const EdgeInsets.symmetric(horizontal: 10),
                  minimumSize: const Size(0, 32),
                  tapTargetSize: MaterialTapTargetSize.shrinkWrap,
                  textStyle: small,
                ),
                icon: Icon(_copied ? Icons.check : Icons.copy, size: 13),
                label: Text(L10n.t(_copied ? 'copied' : 'copy')),
              ),
            ],
          ),
        ),
        Scrollbar(
          controller: _scroll,
          child: SingleChildScrollView(
            controller: _scroll,
            scrollDirection: Axis.horizontal,
            padding: const EdgeInsets.fromLTRB(14, 10, 14, 12),
            child: SelectableText(
              widget.code,
              style: TextStyle(
                fontFamily: MemoTheme.monoFont,
                fontSize: 12.5,
                height: 1.55,
                color: c.textMain,
              ),
            ),
          ),
        ),
      ],
    );
  }
}
