import 'package:flutter/material.dart';
import 'package:flutter/services.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:path/path.dart' as p;

import '../core/friendly_error.dart';
import '../core/l10n.dart';
import '../core/theme.dart';
import '../models/local_model.dart';
import '../providers/models_provider.dart';
import '../providers/chat_provider.dart';
import '../providers/provider_provider.dart';

/// Dialog to configure model launch settings (ctx size, gpu layers) and start it.
class ModelConfigDialog extends ConsumerStatefulWidget {
  final LocalModel model;

  const ModelConfigDialog({super.key, required this.model});

  @override
  ConsumerState<ModelConfigDialog> createState() => _ModelConfigDialogState();
}

class _ModelConfigDialogState extends ConsumerState<ModelConfigDialog> {
  // Free-text fallback, only ever used when widget.model.maxContext is 0
  // (unknown — the backend's GGUF parser didn't recognize this model's
  // architecture) and the slider therefore has nothing real to bound itself
  // against.
  late final TextEditingController _ctxSizeController;
  late int _ctxSize;
  // Memo picks the size (largest that fits the model and the free memory) until
  // the person chooses one. The choice is saved per model by the backend.
  late bool _ctxAuto;
  // Empty = "auto": let the backend size n_gpu_layers from the model vs. VRAM
  // (chat) or run on CPU (embedding, the deliberate default). A hardcoded
  // number here used to be sent verbatim, bypassing that detection entirely —
  // every model started with exactly 33 layers regardless of GPU or size.
  final _gpuLayersController = TextEditingController();

  bool _starting = false;
  String? _selectedEmbeddingPath;
  String _runningEmbeddingPath = '';
  String _statusMessage = '';

  @override
  void initState() {
    super.initState();
    // Never above the model's own max. 8192 is only where the slider starts when
    // the person switches automatic off.
    final maxContext = widget.model.maxContext;
    final chosen = widget.model.ctxSize;
    _ctxAuto = chosen <= 0;
    _ctxSize = _ctxAuto ? 8192 : chosen;
    if (maxContext > 0 && _ctxSize > maxContext) _ctxSize = maxContext;
    _ctxSizeController = TextEditingController(text: '$_ctxSize');
    WidgetsBinding.instance.addPostFrameCallback((_) => _preselectEmbedding());
  }

  /// Pre-selects the embedding model that already runs, the first one
  /// otherwise. Always taking the first silently switched the memory model on
  /// every chat model start, and another model means embedding all memories
  /// again.
  Future<void> _preselectEmbedding() async {
    var running = '';
    try {
      final status = await ref.read(apiClientProvider).getEmbeddingStatus();
      if (status.running) running = status.modelPath;
    } catch (_) {
      // Not reachable: fall back to the first one.
    }
    if (!mounted) return;
    final models = ref.read(localModelsProvider).valueOrNull ?? [];
    final embeddingModels = models.where((m) => m.isEmbedding).toList();
    setState(() {
      _runningEmbeddingPath = running;
      if (_selectedEmbeddingPath != null) return; // picked meanwhile
      if (embeddingModels.any((m) => m.path == running)) {
        _selectedEmbeddingPath = running;
      } else if (embeddingModels.isNotEmpty) {
        _selectedEmbeddingPath = embeddingModels.first.path;
      }
    });
  }

  /// Starting [path] would replace the embedding model that runs now.
  bool _switchesEmbedding(String? path) =>
      path != null && _runningEmbeddingPath.isNotEmpty && path != _runningEmbeddingPath;

  Widget _switchWarning() => Padding(
        padding: const EdgeInsets.only(top: 8),
        child: Text(
          L10n.t('embedding_switch_warning'),
          style: TextStyle(fontSize: 11, color: MemoTheme.warningOrange),
        ),
      );

  @override
  void dispose() {
    _ctxSizeController.dispose();
    _gpuLayersController.dispose();
    super.dispose();
  }

  Future<void> _startModel() async {
    final model = widget.model;
    // widget.model.maxContext == 0 falls back to the free-text field
    // (_ConfigField below); otherwise the slider owns _ctxSize directly and
    // has already structurally clamped it to widget.model.maxContext.
    // 0 and -1 both mean automatic; -1 also forgets an earlier choice.
    final ctx = _ctxAuto
        ? (widget.model.ctxSize > 0 ? -1 : 0)
        : widget.model.maxContext > 0
        ? _ctxSize
        : (int.tryParse(_ctxSizeController.text) ?? 0);
    final isEmbeddingModel = widget.model.isEmbedding;
    // Empty field => auto: -1 tells the backend to size GPU offload itself
    // for a chat model; embedding models default to CPU (0), matching the
    // backend's EmbeddingGPULayers rationale.
    final gpuLayersText = _gpuLayersController.text.trim();
    final gpuAutoDefault = isEmbeddingModel ? 0 : -1;
    final gpuLayers = gpuLayersText.isEmpty
        ? gpuAutoDefault
        : (int.tryParse(gpuLayersText) ?? gpuAutoDefault);

    setState(() {
      _starting = true;
      _statusMessage =
          '⏳ ${isEmbeddingModel ? L10n.t('start_embedding') : L10n.t('start_model')}...';
    });

    // A large model takes a while, and the window can be closed meanwhile. The
    // model takes over the chat all the same, and how it went is still told.
    final app = ProviderScope.containerOf(context, listen: false);
    final messenger = ScaffoldMessenger.of(context);
    final undoColor = MemoTheme.of(context).textInverse;

    // Whoever starts a chat model wants its answers, so it takes over from the
    // provider that was selected; the snackbar offers the way back.
    var replacedProvider = '';
    try {
      if (isEmbeddingModel) {
        await app
            .read(apiClientProvider)
            .startEmbeddingModel(path: model.path, gpuLayers: gpuLayers);
        app.invalidate(embeddingStatusProvider);
      } else {
        // 1. Start the main chat model
        await app
            .read(apiClientProvider)
            .startModel(
              path: model.path,
              ctxSize: ctx,
              gpuLayers: gpuLayers,
            );
        app.invalidate(localModelsProvider);
        app.invalidate(modelStatusProvider);
        replacedProvider = await app.read(activeProviderTypeProvider.future);
        if (replacedProvider.isNotEmpty) {
          await app.read(activeProviderTypeProvider.notifier).setActive('');
        }

        // 2. Start embedding model if selected and main model is not an embedding model
        if (_selectedEmbeddingPath != null) {
          if (mounted) {
            setState(() {
              _statusMessage =
                  '⏳ ${L10n.t('embedding_model')} ${L10n.t('starting')}...';
            });
          }

          try {
            await app
                .read(apiClientProvider)
                .startEmbeddingModel(
                  path: _selectedEmbeddingPath!,
                  gpuLayers: 0,
                );
            app.invalidate(embeddingStatusProvider);
          } catch (e) {
            debugPrint('Embedding start error: ${FriendlyError.describeGeneric(e)}');
            // Don't block — embedding is optional, show warning
            messenger.showSnackBar(
              SnackBar(
                content: Text(
                  '⚠️ ${L10n.t('embedding_model')}: ${FriendlyError.describe(e)}',
                ),
                backgroundColor: MemoTheme.warningOrange,
              ),
            );
          }
        }
      }

      final providers = app.read(activeProviderTypeProvider.notifier);
      if (mounted && (ModalRoute.of(context)?.isActive ?? false)) {
        Navigator.of(context).pop();
      }
      messenger.showSnackBar(
        SnackBar(
          content: Text(
            isEmbeddingModel
                ? '✅ ${model.filename} ${L10n.t('starting')}...'
                : L10n.t('model_now_answers', {
                    'name': p.basenameWithoutExtension(model.filename),
                  }),
          ),
          backgroundColor: MemoTheme.green,
          duration: Duration(seconds: replacedProvider.isEmpty ? 4 : 8),
          action: replacedProvider.isEmpty
              ? null
              : SnackBarAction(
                  label: L10n.t('model_answers_undo'),
                  textColor: undoColor,
                  onPressed: () => providers.setActive(replacedProvider),
                ),
        ),
      );
    } catch (e) {
      messenger.showSnackBar(
        SnackBar(content: Text('${L10n.t('error')}: ${FriendlyError.describe(e)}')),
      );
    } finally {
      if (mounted) {
        setState(() {
          _starting = false;
          _statusMessage = '';
        });
      }
    }
  }

  @override
  Widget build(BuildContext context) {
    final models = ref.watch(localModelsProvider).valueOrNull ?? [];
    final embeddingModels = models.where((m) => m.isEmbedding).toList();
    final isEmbeddingModel = widget.model.isEmbedding;
    final status = ref.watch(modelStatusProvider).valueOrNull;
    final replaces =
        !isEmbeddingModel &&
            (status?.running ?? false) &&
            status!.modelPath.isNotEmpty &&
            status.modelPath != widget.model.path
        ? p.basenameWithoutExtension(status.modelPath)
        : '';

    return Dialog(
      backgroundColor: MemoTheme.of(context).bgApp,
      shape: RoundedRectangleBorder(
        borderRadius: BorderRadius.circular(MemoTheme.radiusMd),
      ),
      child: Container(
        width: 440,
        padding: EdgeInsets.all(24),
        // Scrollable so the on-screen keyboard (mobile / mobile web) can't
        // cover the lower fields or the Start button — Dialog already lifts
        // itself above the keyboard, but the fixed-height Column of text
        // fields would otherwise just overflow.
        child: SingleChildScrollView(
          child: Column(
          mainAxisSize: MainAxisSize.min,
          crossAxisAlignment: CrossAxisAlignment.start,
          children: [
            Text(
              L10n.t('model_config'),
              style: Theme.of(context).textTheme.titleLarge?.copyWith(
                fontWeight: FontWeight.bold,
                color: MemoTheme.of(context).textMain,
              ),
            ),
            SizedBox(height: 8),
            Text(
              widget.model.filename,
              style: TextStyle(color: MemoTheme.accent, fontSize: 13),
              maxLines: 2,
              overflow: TextOverflow.ellipsis,
            ),
            if (replaces.isNotEmpty) ...[
              SizedBox(height: 6),
              Text(
                L10n.t('model_replaces_running', {'name': replaces}),
                style: TextStyle(
                  fontSize: 12,
                  color: MemoTheme.of(context).textDim,
                ),
              ),
            ],
            SizedBox(height: 24),

            if (!isEmbeddingModel) ...[
              Text(
                L10n.t('ctx_size'),
                style: TextStyle(fontWeight: FontWeight.w600, fontSize: 13),
              ),
              SizedBox(height: 4),
              Text(
                L10n.t('ctx_size_desc'),
                style: TextStyle(
                  fontSize: 11,
                  color: MemoTheme.of(context).textDim,
                ),
              ),
              SizedBox(height: 4),
              Row(
                children: [
                  Expanded(
                    child: Text(
                      L10n.t('ctx_size_auto'),
                      style: TextStyle(fontSize: 13),
                    ),
                  ),
                  Switch(
                    key: const Key('ctx_size_auto'),
                    value: _ctxAuto,
                    activeThumbColor: MemoTheme.accent,
                    onChanged: _starting
                        ? null
                        : (v) => setState(() => _ctxAuto = v),
                  ),
                ],
              ),
              if (_ctxAuto)
                Text(
                  L10n.t('ctx_size_auto_desc'),
                  style: TextStyle(
                    fontSize: 11,
                    color: MemoTheme.of(context).textDim,
                  ),
                )
              // Context Size — bounded by the model's own real max when
              // known (see LocalModel.maxContext's doc comment); falls back
              // to a free-text field only when that couldn't be determined.
              else if (widget.model.maxContext > 0)
                _ContextSizeSlider(
                  value: _ctxSize,
                  max: widget.model.maxContext,
                  onChanged: (v) => setState(() => _ctxSize = v),
                )
              else ...[
                _ConfigField(
                  label: L10n.t('ctx_size'),
                  controller: _ctxSizeController,
                  hint: '8192',
                ),
                SizedBox(height: 4),
                Text(
                  L10n.t('ctx_size_max_unknown'),
                  style: TextStyle(fontSize: 11, color: MemoTheme.warningOrange),
                ),
              ],
              SizedBox(height: 16),
            ],

            // GPU Layers — empty means auto-detect (see _gpuLayersController).
            _ConfigField(
              label: L10n.t('gpu_layers'),
              controller: _gpuLayersController,
              hint: L10n.t('gpu_layers_auto'),
            ),
            SizedBox(height: 4),
            Text(
              L10n.t('gpu_layers_auto_desc'),
              style: TextStyle(fontSize: 11, color: MemoTheme.of(context).textDim),
            ),
            SizedBox(height: 16),

            // Embedding Model Selector — only show when starting a chat model
            if (!isEmbeddingModel) ...[
              SizedBox(height: 20),
              Divider(color: MemoTheme.of(context).borderSoft),
              SizedBox(height: 12),
              Row(
                children: [
                  Icon(Icons.memory, size: 16, color: MemoTheme.accent),
                  SizedBox(width: 8),
                  Expanded(
                    child: Text(
                      L10n.t('embedding_model'),
                      style: TextStyle(
                        fontWeight: FontWeight.w600,
                        fontSize: 13,
                        color: MemoTheme.of(context).textMain,
                      ),
                    ),
                  ),
                ],
              ),
              SizedBox(height: 4),
              Text(
                L10n.t('embedding_hint'),
                style: TextStyle(
                  fontSize: 11,
                  color: MemoTheme.of(context).textDim,
                ),
              ),
              SizedBox(height: 8),
              Container(
                constraints: embeddingModels.isEmpty
                    ? const BoxConstraints(minHeight: 40)
                    : const BoxConstraints.tightFor(height: 40),
                alignment: Alignment.centerLeft,
                decoration: BoxDecoration(
                  color: MemoTheme.of(context).bgPanel,
                  borderRadius: BorderRadius.circular(MemoTheme.radiusSm),
                  border: Border.all(color: MemoTheme.of(context).borderSoft),
                ),
                padding: EdgeInsets.symmetric(
                  horizontal: 12,
                  vertical: embeddingModels.isEmpty ? 8 : 0,
                ),
                child: embeddingModels.isEmpty
                    ? Row(
                        children: [
                          Icon(
                            Icons.warning_amber_rounded,
                            size: 16,
                            color: MemoTheme.warningOrange,
                          ),
                          SizedBox(width: 8),
                          Expanded(
                            child: Text(
                              L10n.t('no_embedding_model'),
                              style: TextStyle(
                                fontSize: 12,
                                color: MemoTheme.warningOrange,
                              ),
                            ),
                          ),
                        ],
                      )
                    : DropdownButtonHideUnderline(
                        child: DropdownButton<String>(
                          isExpanded: true,
                          dropdownColor: MemoTheme.of(context).bgPanel.withValues(alpha: 1.0),
                          elevation: 8,
                          value: _selectedEmbeddingPath,
                          style: TextStyle(
                            fontSize: 12,
                            color: MemoTheme.of(context).textMain,
                          ),
                          icon: Icon(
                            Icons.arrow_drop_down,
                            color: MemoTheme.of(context).textDim,
                          ),
                          items: [
                            DropdownMenuItem<String>(
                              value: null,
                              child: Text(
                                L10n.t('no_embedding_selection'),
                                style: TextStyle(
                                  color: MemoTheme.of(context).textDim,
                                  fontSize: 12,
                                ),
                                maxLines: 1,
                                overflow: TextOverflow.ellipsis,
                              ),
                            ),
                            ...embeddingModels.map(
                              (m) => DropdownMenuItem(
                                value: m.path,
                                child: Text(
                                  '${m.filename}  (${m.sizeFormatted})',
                                  style: TextStyle(fontSize: 12),
                                  overflow: TextOverflow.ellipsis,
                                ),
                              ),
                            ),
                          ],
                          onChanged: (v) {
                            setState(() => _selectedEmbeddingPath = v);
                          },
                        ),
                      ),
              ),
              if (_switchesEmbedding(_selectedEmbeddingPath)) _switchWarning(),
            ],
            if (isEmbeddingModel && _switchesEmbedding(widget.model.path))
              _switchWarning(),

            SizedBox(height: 24),

            // Status message while starting
            if (_statusMessage.isNotEmpty)
              Padding(
                padding: EdgeInsets.only(bottom: 12),
                child: Column(
                  crossAxisAlignment: CrossAxisAlignment.start,
                  children: [
                    Row(
                      children: [
                        SizedBox(
                          width: 14,
                          height: 14,
                          child: CircularProgressIndicator(
                            strokeWidth: 2,
                            color: MemoTheme.accent,
                          ),
                        ),
                        SizedBox(width: 8),
                        Expanded(
                          child: Text(
                            _statusMessage,
                            style: TextStyle(fontSize: 12, color: MemoTheme.accent),
                          ),
                        ),
                      ],
                    ),
                    // Loading a multi-GB GGUF (first cold read off disk,
                    // especially) can genuinely take close to a minute — the
                    // backend itself budgets up to 180s (chat model) / ~6min
                    // across retries (embedding) before giving up. Without
                    // this, a first-time user watching the spinner sit still
                    // that long has no way to tell "still working" apart from
                    // "frozen."
                    Padding(
                      padding: EdgeInsets.only(left: 22, top: 4),
                      child: Text(
                        L10n.t('model_start_slow_hint'),
                        style: TextStyle(fontSize: 11, color: MemoTheme.of(context).textDim),
                      ),
                    ),
                  ],
                ),
              ),

            // Actions
            SizedBox(
              width: double.infinity,
              child: Wrap(
                alignment: WrapAlignment.end,
                crossAxisAlignment: WrapCrossAlignment.center,
                spacing: 12,
                runSpacing: 8,
                children: [
                  TextButton(
                    onPressed: _starting
                        ? null
                        : () => Navigator.of(context).pop(),
                    child: Text(
                      L10n.t('cancel'),
                      style: TextStyle(color: MemoTheme.of(context).textDim),
                    ),
                  ),
                  ElevatedButton(
                    onPressed: _starting ? null : _startModel,
                    style: ElevatedButton.styleFrom(
                      backgroundColor: MemoTheme.accent,
                      foregroundColor: MemoTheme.of(context).textInverse,
                      padding: EdgeInsets.symmetric(horizontal: 24, vertical: 12),
                    ),
                    child: _starting
                        ? SizedBox(
                            width: 16,
                            height: 16,
                            child: CircularProgressIndicator(
                              strokeWidth: 2,
                              color: MemoTheme.of(context).textInverse,
                            ),
                          )
                        : Text(
                            isEmbeddingModel
                                ? L10n.t('start_embedding')
                                : L10n.t('start_model'),
                          ),
                  ),
                ],
              ),
            ),
          ],
          ),
        ),
      ),
    );
  }
}

/// Bounded context-size control (BUG fix: the previous free-text field
/// accepted any value the user typed, including far more than a given model
/// actually supports — e.g. 10,000,000 against a model trained for 131,072
/// — which crashed llama-server outright at startup instead of failing
/// cleanly). A plain [Slider]'s own `max` makes an out-of-range value
/// structurally unreachable, not just discouraged by a hint string.
class _ContextSizeSlider extends StatelessWidget {
  final int value;
  final int max;
  final ValueChanged<int> onChanged;

  static const _minContext = 512;

  const _ContextSizeSlider({
    required this.value,
    required this.max,
    required this.onChanged,
  });

  @override
  Widget build(BuildContext context) {
    // A model whose real max is already below the usual floor (rare, but
    // possible for a tiny/legacy conversion) still needs a valid [min, max]
    // range for Slider — collapse to a fixed point rather than crashing.
    final sliderMin = _minContext < max ? _minContext : max;

    return Column(
      crossAxisAlignment: CrossAxisAlignment.start,
      children: [
        Text(
          L10n.t('ctx_size_of_max', {'cur': '$value', 'max': '$max'}),
          style: TextStyle(fontSize: 12, color: MemoTheme.of(context).textDim),
        ),
        Slider(
          value: value.toDouble().clamp(sliderMin.toDouble(), max.toDouble()),
          min: sliderMin.toDouble(),
          max: max.toDouble(),
          activeColor: MemoTheme.accent,
          label: '$value',
          onChanged: sliderMin == max
              ? null
              : (v) => onChanged(v.round()),
        ),
      ],
    );
  }
}

class _ConfigField extends StatelessWidget {
  final String label;
  final TextEditingController controller;
  final String hint;

  const _ConfigField({
    required this.label,
    required this.controller,
    required this.hint,
  });

  @override
  Widget build(BuildContext context) {
    return Row(
      children: [
        SizedBox(
          width: 120,
          child: Text(
            label,
            style: TextStyle(fontWeight: FontWeight.w500, fontSize: 13),
          ),
        ),
        Expanded(
          child: SizedBox(
            height: 36,
            child: TextField(
              controller: controller,
              keyboardType: TextInputType.number,
              inputFormatters: [FilteringTextInputFormatter.digitsOnly],
              style: TextStyle(fontSize: 13),
              decoration: InputDecoration(
                hintText: hint,
                contentPadding: EdgeInsets.symmetric(horizontal: 12),
                filled: true,
                fillColor: MemoTheme.of(context).bgPanel,
                border: OutlineInputBorder(
                  borderRadius: BorderRadius.circular(MemoTheme.radiusSm),
                  borderSide: BorderSide(
                    color: MemoTheme.of(context).borderSoft,
                  ),
                ),
                enabledBorder: OutlineInputBorder(
                  borderRadius: BorderRadius.circular(MemoTheme.radiusSm),
                  borderSide: BorderSide(
                    color: MemoTheme.of(context).borderSoft,
                  ),
                ),
                focusedBorder: OutlineInputBorder(
                  borderRadius: BorderRadius.circular(MemoTheme.radiusSm),
                  borderSide: BorderSide(color: MemoTheme.accent),
                ),
              ),
            ),
          ),
        ),
      ],
    );
  }
}
