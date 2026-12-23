// SPDX-License-Identifier: AGPL-3.0-or-later

import 'dart:convert';

import 'package:flutter/material.dart';

import '../../core/l10n.dart';
import '../../core/theme.dart';
import '../../models/agent.dart';
import '../../models/agent_timeline.dart';

/// The parts of a preview the backend sends: a sentence, then the changed lines.
({String summary, List<String> lines}) splitPermissionPreview(String preview) {
  const open = '```diff\n';
  final at = preview.indexOf(open);
  if (at < 0) return (summary: preview.trim(), lines: const []);
  var body = preview.substring(at + open.length);
  if (body.endsWith('\n```')) body = body.substring(0, body.length - 4);
  return (summary: preview.substring(0, at).trim(), lines: body.split('\n'));
}

/// Folder a command runs in: its own `cwd` argument, inside [base].
String permissionFolder(String? base, dynamic cwdArg) {
  final sub = cwdArg is String ? cwdArg.trim() : '';
  if (sub.isEmpty) return base ?? '';
  if (base == null || sub.startsWith('/') || RegExp(r'^[A-Za-z]:').hasMatch(sub)) {
    return sub;
  }
  return '$base${base.contains(r'\') ? r'\' : '/'}$sub';
}

final _secretName = RegExp(
  r'(api_?key|token|password|passwd|secret|authorization)',
  caseSensitive: false,
);

/// Everything a person needs to decide about a tool call: the command and its
/// folder, the file and its changed lines, or the plain arguments. Nothing is
/// left out silently; what is folded away says so and opens with a tap.
class PermissionDetails extends StatefulWidget {
  final AgentEvent event;
  const PermissionDetails({super.key, required this.event});

  @override
  State<PermissionDetails> createState() => _PermissionDetailsState();
}

class _PermissionDetailsState extends State<PermissionDetails> {
  static const _shownLines = 40;

  bool _allLines = false;
  bool _allArguments = false;

  @override
  Widget build(BuildContext context) {
    final event = widget.event;
    final args = toolArgsAsMap(event.args) ?? const <String, dynamic>{};
    final isCommand =
        event.toolName == 'run_command' || event.toolName == 'run_command_readonly';
    final command = args['command'];
    final path = args['path'];
    final preview = isCommand
        ? (summary: '', lines: const <String>[])
        : splitPermissionPreview(event.preview ?? '');
    final hasPreview = preview.summary.isNotEmpty || preview.lines.isNotEmpty;

    final children = <Widget>[
      if (isCommand && command is String) ...[
        _label(L10n.t('permission_command')),
        _box(SelectableText(command, style: _mono(context))),
      ],
      if (!isCommand && path is String && path.isNotEmpty) ...[
        _label(L10n.t('permission_file')),
        SelectableText(path, style: _mono(context)),
      ],
      if (isCommand || path is String) ..._folder(event, args),
      if (hasPreview) ..._preview(context, preview),
      if (!isCommand && !hasPreview) ..._arguments(context, args, skipPath: true),
      if (hasPreview && args.isNotEmpty) ...[
        Align(
          alignment: AlignmentDirectional.centerStart,
          child: TextButton(
            onPressed: () => setState(() => _allArguments = !_allArguments),
            child: Text(L10n.t(
                _allArguments ? 'permission_hide_details' : 'permission_show_details')),
          ),
        ),
        if (_allArguments) ..._arguments(context, args),
      ],
    ];
    if (children.isEmpty) return const SizedBox.shrink();
    return Column(
      mainAxisSize: MainAxisSize.min,
      crossAxisAlignment: CrossAxisAlignment.stretch,
      children: children,
    );
  }

  TextStyle _mono(BuildContext context) => TextStyle(
        fontFamily: MemoTheme.monoFont,
        fontSize: 12.5,
        height: 1.4,
        color: MemoTheme.of(context).textMain,
      );

  Widget _label(String text) => Padding(
        padding: const EdgeInsets.only(top: 10, bottom: 4),
        child: Text(
          text,
          style: TextStyle(fontSize: 11.5, color: MemoTheme.of(context).textDim),
        ),
      );

  Widget _box(Widget child) => Container(
        constraints: const BoxConstraints(maxHeight: 260),
        decoration: BoxDecoration(
          color: MemoTheme.of(context).bgElement,
          borderRadius: BorderRadius.circular(MemoTheme.radiusSm),
        ),
        child: SingleChildScrollView(
          padding: const EdgeInsets.symmetric(horizontal: 10, vertical: 8),
          child: child,
        ),
      );

  List<Widget> _folder(AgentEvent event, Map<String, dynamic> args) {
    final folder = permissionFolder(event.cwd, args['cwd']);
    if (folder.isEmpty) return const [];
    return [
      _label(L10n.t('permission_folder')),
      SelectableText(folder, style: _mono(context)),
    ];
  }

  List<Widget> _preview(
    BuildContext context,
    ({String summary, List<String> lines}) preview,
  ) {
    final cut = !_allLines && preview.lines.length > _shownLines;
    final lines = cut ? preview.lines.take(_shownLines) : preview.lines;
    return [
      if (preview.summary.isNotEmpty)
        Padding(
          padding: const EdgeInsets.only(top: 10, bottom: 6),
          child: SelectableText(
            preview.summary,
            style: TextStyle(fontSize: 13, color: MemoTheme.of(context).textMain),
          ),
        ),
      if (preview.lines.isNotEmpty)
        _box(Column(
          mainAxisSize: MainAxisSize.min,
          crossAxisAlignment: CrossAxisAlignment.stretch,
          children: [for (final line in lines) _diffLine(context, line)],
        )),
      if (cut)
        Align(
          alignment: AlignmentDirectional.centerStart,
          child: TextButton(
            onPressed: () => setState(() => _allLines = true),
            child: Text(L10n.t(
              'permission_show_all_lines',
              {'n': '${preview.lines.length}'},
            )),
          ),
        ),
    ];
  }

  Widget _diffLine(BuildContext context, String line) {
    final Color? tint = line.startsWith('+')
        ? MemoTheme.green
        : line.startsWith('-')
            ? MemoTheme.red
            : null;
    return Container(
      color: tint?.withValues(alpha: 0.12),
      child: Text(
        line,
        style: _mono(context).copyWith(
          color: tint ?? MemoTheme.of(context).textDim,
        ),
      ),
    );
  }

  List<Widget> _arguments(
    BuildContext context,
    Map<String, dynamic> args, {
    bool skipPath = false,
  }) {
    return [
      for (final entry in args.entries)
        if (!(skipPath && entry.key == 'path')) ...[
          _label(entry.key),
          _box(SelectableText(
            _secretName.hasMatch(entry.key)
                ? L10n.t('permission_secret_hidden')
                : _text(entry.value),
            style: _mono(context),
          )),
        ],
    ];
  }

  String _text(dynamic value) {
    if (value is String) return value;
    try {
      return const JsonEncoder.withIndent('  ').convert(value);
    } catch (_) {
      return '$value';
    }
  }
}
