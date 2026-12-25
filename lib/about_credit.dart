import 'dart:async';

import 'package:flutter/material.dart';
import 'package:flutter/services.dart';
import 'package:url_launcher/url_launcher.dart';

import 'app_layout.dart';
import 'remote_widgets.dart';

/// 「关于」对话框里的署名条目（0.2.30 新增，0.9.3 改造）。
///
/// 展示形式：一行一个独立卡片框，`label name`——label 为灰色小字（如 `author : `），
/// name 为品牌色文字。卡片底色 / 描边 / 圆角全部取 App 主题语义色，与海报卡片同一套。
/// 默认整框可点击跳转 [url]；传 [onEggTrigger] 时改为「按钮语义、连点
/// [eggTapCount] 次触发」——用于作者彩蛋。每次点击都有按下效果（水波纹 +
/// 轻微缩放 + 震动），计数进度以小圆点显示，窗口内没点满自动清零。
class AboutCredit extends StatefulWidget {
  const AboutCredit({
    super.key,
    required this.name,
    required this.url,
    this.label = '',
    this.labelFontSize = 12,
    this.onEggTrigger,
  });

  /// 显示的名字（蓝色文字）。
  final String name;

  /// 前缀标签（灰色小字），如 `author : ` / `repository : `。
  final String label;

  /// 标签字号。
  final double labelFontSize;

  /// 点击后打开的地址。
  final String url;

  /// 连点 [eggTapCount] 次触发（作者彩蛋）。传入后点击不再跳转。
  final VoidCallback? onEggTrigger;

  /// 彩蛋连点次数（0.9.3 rc.10 起连点 5 次，替代长按 5 秒：
  /// 长按无过程反馈、TV 遥控触发不了，真机上极易被判定为没生效）。
  static const eggTapCount = 5;

  /// 连点计数窗口：首点后须在窗口内点满，超时清零重新计数。
  static const eggTapWindow = Duration(seconds: 3);

  @override
  State<AboutCredit> createState() => _AboutCreditState();
}

class _AboutCreditState extends State<AboutCredit> {
  Timer? _windowTimer;
  int _tapCount = 0;
  bool _pressed = false;

  void _handleTap() {
    if (widget.onEggTrigger == null) return;
    _tapCount++;
    if (_tapCount >= AboutCredit.eggTapCount) {
      _windowTimer?.cancel();
      _windowTimer = null;
      _tapCount = 0;
      HapticFeedback.mediumImpact();
      widget.onEggTrigger?.call();
    } else {
      HapticFeedback.selectionClick();
      // 首点开启计数窗口；后续点击不延长窗口，窗口内没点满清零。
      _windowTimer ??= Timer(AboutCredit.eggTapWindow, () {
        _windowTimer = null;
        if (mounted) setState(() => _tapCount = 0);
      });
    }
    if (mounted) setState(() {});
  }

  void _setPressed(bool value) {
    if (_pressed == value || !mounted) return;
    setState(() => _pressed = value);
  }

  @override
  void dispose() {
    _windowTimer?.cancel();
    super.dispose();
  }

  @override
  Widget build(BuildContext context) {
    final color = Theme.of(context).colorScheme;
    // 整行（label + 名字）作为一个卡片框：底色 / 描边 / 圆角全部取 App 主题
    // 语义色，与海报卡片同一套（surfaceContainerLow + outlineVariant + 14px）。
    // 用 Wrap 而非 Row，长名字（repository 行）在窄屏能自动换行，不溢出。
    final content = Wrap(
      crossAxisAlignment: WrapCrossAlignment.center,
      children: [
        if (widget.label.isNotEmpty)
          Text(
            widget.label,
            style: TextStyle(
              color: color.onSurfaceVariant,
              fontSize: widget.labelFontSize,
            ),
          ),
        Text(
          widget.name,
          style: TextStyle(color: color.primary, fontWeight: FontWeight.w600),
        ),
      ],
    );
    // 卡片视觉：1px 描边 + 14px 圆角 + 上下 20px 留白（热区高度约 62px）。
    final card = Container(
      decoration: BoxDecoration(
        border: Border.all(color: color.outlineVariant, width: 1),
        borderRadius: BorderRadius.circular(14),
      ),
      padding: const EdgeInsets.symmetric(horizontal: 16, vertical: 20),
      child: widget.onEggTrigger == null
          ? content
          : Row(
              children: [
                Expanded(child: content),
                // 连点进度：点过之后亮起对应数量的小圆点，点满触发后清零。
                if (_tapCount > 0)
                  Row(
                    mainAxisSize: MainAxisSize.min,
                    children: [
                      for (var i = 0; i < AboutCredit.eggTapCount; i++)
                        Container(
                          key: ValueKey('about-egg-dot-$i'),
                          width: 6,
                          height: 6,
                          margin: const EdgeInsets.only(left: 4),
                          decoration: BoxDecoration(
                            shape: BoxShape.circle,
                            color: i < _tapCount
                                ? color.primary
                                : color.outlineVariant,
                          ),
                        ),
                    ],
                  ),
              ],
            ),
    );
    // Material 提供卡片底色并把水波纹裁到圆角内，两种框外观完全一致。
    final material = Material(
      color: color.surfaceContainerLow,
      borderRadius: BorderRadius.circular(14),
      clipBehavior: Clip.antiAlias,
      child: card,
    );
    if (widget.onEggTrigger != null) {
      // 0.9.4：电视上统一走 RemoteTarget（与全站按钮同一套 2.5px 主色焦点
      // 描边 + 淡底），遥控方向键移到作者框后连按 OK（select/enter →
      // ActivateIntent）同样计数触发；InkWell 的 focusColor 在电视上太淡，
      // 与其它按钮的焦点语言不一致。
      if (AppLayout.isTelevision(context)) {
        return RemoteTarget(
          key: ValueKey('about-credit-${widget.name}'),
          onPressed: _handleTap,
          label: '作者 ${widget.name}，连点 ${AboutCredit.eggTapCount} 次解锁',
          child: Material(
            color: color.surfaceContainerLow,
            borderRadius: BorderRadius.circular(14),
            clipBehavior: Clip.antiAlias,
            child: card,
          ),
        );
      }
      // 作者：整框按钮、连点 5 次触发彩蛋。InkWell 自带按下水波纹/高亮，
      // 再叠一层轻微缩放，按下效果明确；InkWell 可聚焦，TV 遥控方向键
      // 移到作者框后连按 OK（全局 Shortcuts 把 select 映射为
      // ActivateIntent，见 main.dart）同样计数触发。
      // SelectionContainer.disabled 禁掉系统文本选择，避免连点选中文字。
      return Semantics(
        button: true,
        child: SelectionContainer.disabled(
          child: AnimatedScale(
            scale: _pressed ? 0.98 : 1,
            duration: const Duration(milliseconds: 90),
            child: Material(
              color: color.surfaceContainerLow,
              borderRadius: BorderRadius.circular(14),
              clipBehavior: Clip.antiAlias,
              child: InkWell(
                key: ValueKey('about-credit-${widget.name}'),
                onTap: _handleTap,
                onTapDown: (_) => _setPressed(true),
                onTapUp: (_) => _setPressed(false),
                onTapCancel: () => _setPressed(false),
                borderRadius: BorderRadius.circular(14),
                splashColor: color.primary.withValues(alpha: .18),
                highlightColor: color.primary.withValues(alpha: .10),
                focusColor: color.primary.withValues(alpha: .14),
                child: card,
              ),
            ),
          ),
        ),
      );
    }
    // 仓库：整框可点击，跳 GitHub。电视上同样走 RemoteTarget 统一焦点样式。
    if (AppLayout.isTelevision(context)) {
      return RemoteTarget(
        key: ValueKey('about-credit-${widget.name}'),
        onPressed: () => _open(context),
        label: '打开项目仓库 ${widget.name}',
        child: material,
      );
    }
    return InkWell(
      key: ValueKey('about-credit-${widget.name}'),
      onTap: () => _open(context),
      child: material,
    );
  }

  /// 用系统浏览器打开链接。
  Future<void> _open(BuildContext context) async {
    final uri = Uri.tryParse(widget.url);
    final messenger = ScaffoldMessenger.maybeOf(context);
    if (uri == null) {
      messenger?.showSnackBar(const SnackBar(content: Text('链接无效')));
      return;
    }
    try {
      final ok = await launchUrl(uri, mode: LaunchMode.externalApplication);
      if (!ok) {
        messenger?.showSnackBar(const SnackBar(content: Text('未能打开浏览器')));
      }
    } catch (_) {
      messenger?.showSnackBar(const SnackBar(content: Text('未能打开浏览器')));
    }
  }
}

/// 底部「来源仓库」单行小字（0.9.3 rc.8）：灰色、不可点。
class AboutSourceRepos extends StatelessWidget {
  const AboutSourceRepos({super.key, required this.text});

  final String text;

  @override
  Widget build(BuildContext context) {
    return Align(
      alignment: Alignment.centerLeft,
      child: Padding(
        padding: const EdgeInsets.only(top: 10),
        child: Text(
          text,
          key: const ValueKey('about-source-repos'),
          style: TextStyle(
            color: Theme.of(context).colorScheme.onSurfaceVariant,
            fontSize: 11,
          ),
        ),
      ),
    );
  }
}
