import 'package:flutter/material.dart';
import 'package:flutter/rendering.dart';

import 'app_layout.dart';
import 'search_input.dart';
import 'tv_keyboard.dart';

import 'package:flutter/services.dart';

/// 把获得焦点的控件滚进可视区域（0.8.7）。
///
/// `Scrollable.ensureVisible` 默认的对齐方式 `keepVisibleAtEnd` 只适合
/// "往下 / 往右"走：焦点在视口上方时，它把控件对齐到视口**底部**，
/// 遥控器从列表底部往上一格就滚不动。这里先看控件落在哪一层视口的
/// 哪一侧，再决定用 `keepVisibleAtStart` 还是 `keepVisibleAtEnd`。
void _revealFocused(BuildContext context) {
  final box = context.findRenderObject();
  if (box is! RenderBox || !box.attached || !box.hasSize) return;
  var policy = ScrollPositionAlignmentPolicy.keepVisibleAtEnd;
  final rect = box.localToGlobal(Offset.zero) & box.size;
  RenderObject? node = box.parent;
  while (node != null) {
    if (node is RenderBox && RenderAbstractViewport.maybeOf(node) != null) {
      // 先提升成 RenderBox 再问「是不是视口」。写 `is RenderAbstractViewport
      // && is RenderBox` 是不行的：两者是并列分支（RenderAbstractViewport 直接
      // 继承 RenderObject，RenderBox 由 RenderViewport 另行实现），Dart 不会把
      // 它提升成交集类型，node 会停在 RenderAbstractViewport 上取不到 size。
      final area = node.localToGlobal(Offset.zero) & node.size;
      if (rect.top < area.top || rect.left < area.left) {
        policy = ScrollPositionAlignmentPolicy.keepVisibleAtStart;
        break;
      }
      if (rect.bottom > area.bottom || rect.right > area.right) break;
    }
    node = node.parent;
  }
  Scrollable.ensureVisible(context, alignmentPolicy: policy);
}

/// 顶栏胶囊的统一高度。
///
/// 站源下拉和「刷剧」在同一行并排，两者必须一样高。0.8.41 站源是 40、刷剧是
/// 33，一行里高低不齐，用户反馈"站源的下拉框明显比刷剧高了"。
///
/// 这里给**两边都加同一个下限**，而不是把站源压到某个像素值：不同设备的系统
/// 字体度量不一样，靠内容自然撑出来的高度会差 1–2px，用同一个下限才能保证
/// 两端在任何字体下都对齐。字号放大时两者都超下限、各自长高，也不会裁字。
const topBarChipHeight = 34.0;

/// 「切换站源」胶囊入口（0.8.2）。
///
/// 首页 AppBar 和榜单页 AppBar 原本都是"裸文字 + 下箭头"，问题一致：
/// - 看不出可点（和标题长得一模一样）；
/// - 电视上 `InkWell` 不参与焦点遍历，遥控器**停不到这里**，等于没有入口。
///
/// 统一成胶囊后：图标 + 名称 + 站源数量 + 箭头，电视下再套 [RemoteTarget]
/// 拿到焦点环 / 放大 / 外发光。
class SourceSwitchPill extends StatelessWidget {
  const SourceSwitchPill({
    super.key,
    required this.label,
    required this.onPressed,
    this.count = 1,
    this.icon,
    this.television,
  });

  final String label;

  /// 该分组下的站源数量；>1 时显示数量徽标。
  final int count;
  final VoidCallback? onPressed;
  final IconData? icon;

  /// 覆盖电视判定（测试用）；为空时读 [AppLayout]。
  final bool? television;

  @override
  Widget build(BuildContext context) {
    final tv = television ?? AppLayout.isTelevision(context);
    final colors = Theme.of(context).colorScheme;
    final enabled = onPressed != null;
    // 0.8.39：手机上也固定显示「站源」两个字。
    //
    // 原来手机显示当前站源名（「红果」），看起来像个静态标题/标签，用户
    // 认不出这里其实是个下拉框（用户原话："不展示文字，本质是个下拉框，
    // 就展示站源二字即可"）。固定成「站源」+ 下箭头，一眼就知道点这里选源；
    // 当前选中的到底是哪个源，弹窗里的勾选状态看得见。
    //
    // 0.8.10 起电视上本来就是这么做的（多站源拼成「黄果 · 红果 · 黄豆 3 源」
    // 会顶出胶囊），现在两端统一。`label` 仍然保留给无障碍朗读用。
    const displayLabel = '站源';
    // 0.8.42：手机端和「刷剧」对齐。
    //
    // 原来是 minHeight 40 + 圆角 12 + 1px 描边 + 16px 字 —— 站在 13px 字、
    // 全圆角、无描边的刷剧按钮旁边，读起来像个"输入框"而不是同一行的按钮，
    // 而且高 7px。现在手机端统一成：同高（[topBarChipHeight]）、全圆胶囊、
    // 去掉描边只留淡填充、字号降到 13（字重 w700，让刷剧的 w800 保持主次）。
    final pill = Container(
      // 用 minHeight + 内边距而不是固定 height：系统字体放大（textScale 2.0）
      // 时固定高度会把文字裁掉，minHeight 能自然长高。
      constraints: BoxConstraints(minHeight: tv ? 40 : topBarChipHeight),
      padding: EdgeInsets.symmetric(
        horizontal: tv ? 12 : 11,
        vertical: tv ? 5 : 6,
      ),
      decoration: BoxDecoration(
        color: tv
            ? colors.surfaceContainerHighest.withValues(alpha: .62)
            // 和下面「默认顺序 / 多选」那些胶囊同一档填充，整页读作一套控件。
            : colors.onSurface.withValues(alpha: .07),
        borderRadius: BorderRadius.circular(tv ? 12 : 999),
        // 电视保留描边（焦点环之外还要有个静态边界）；手机不要描边，
        // 否则又变回"输入框"的观感。
        border: tv
            ? Border.all(
                color: colors.outlineVariant.withValues(alpha: .55),
                width: 1,
              )
            : null,
      ),
      child: Row(
        mainAxisSize: MainAxisSize.min,
        children: [
          // 0.8.40：手机上去掉前置图标。
          //
          // 原来放的是 `Icons.dns_rounded`（服务器机柜），17px 下就是一块
          // 灰方块，用户反馈"站源处仍显示一个框"——看着像占位符，反而把
          // 「站源」两个字压没了。现在只留文字 + 下箭头，一眼就是下拉框。
          // 电视保留图标：遥控器焦点环里有个图形锚点更好认。
          if (tv) ...[
            Icon(
              icon ?? Icons.live_tv_rounded,
              size: 18,
              color: enabled ? colors.primary : colors.onSurfaceVariant,
            ),
            const SizedBox(width: 8),
          ],
          Flexible(
            child: Text(
              displayLabel,
              maxLines: 1,
              overflow: TextOverflow.ellipsis,
              style: TextStyle(
                fontSize: tv ? 16 : 13,
                fontWeight: tv ? FontWeight.w800 : FontWeight.w700,
                color: enabled ? null : colors.onSurfaceVariant,
              ),
            ),
          ),
          // 数量徽标已去掉（0.8.10）：多站源时它会把胶囊撑出可用宽度
          // （手机窄屏实测溢出 1px），电视上又已经固定显示「站源」，
          // 这个数字既放不下也不再必要。
          if (enabled) ...[
            const SizedBox(width: 2),
            Icon(
              Icons.expand_more_rounded,
              size: tv ? 20 : 16,
              color: colors.onSurfaceVariant,
            ),
          ],
        ],
      ),
    );
    if (tv) {
      return RemoteTarget(
        onPressed: onPressed,
        label: '站源：$label${enabled ? '，按确定切换' : '，当前不可用'}',
        child: pill,
      );
    }
    return InkWell(
      borderRadius: BorderRadius.circular(999),
      onTap: onPressed,
      child: pill,
    );
  }
}

/// 焦点装饰的两种画法（0.8.10 重做）。
///
/// 历史教训（写在这里免得下次又走回头路）：
/// - 0.8.7：四边 4px 内边距 + 3px **白**描边 + 1.045 放大 + 外发光。放大和外发光
///   画在自身边界之外，会被横向海报行的视口、封面 `ClipRRect`、弹窗滚动区裁掉，
///   焦点越靠边越明显。
/// - 0.8.9：改成"四角白 L 形标记"，裁剪问题解决了，但电视上看起来像老式
///   摄像机取景框（用户反馈"太丑"）。
/// - 0.8.10：**主色描边 + 内部渐变**。焦点用品牌橙描边（不是刺眼的纯白），
///   海报再加一层自下而上的暗色渐变，观感是"这张卡被托起来了"，
///   全部落在自身矩形之内，父级怎么裁都切不到。
///
/// 0.8.36：**焦点**与**选中**改成两套完全不同的视觉，消除电视上的歧义：
/// - 焦点（遥控器光标停在这里，"待选"）→ 亮色 2.5px 描边 + 轻淡底；
/// - 选中（当前页 / 当前集 / 已勾选）→ 实心主色淡底 + 左侧指示条，**不画描边**。
///
/// 两者同时成立时两套都显示：能一眼分清"我现在停在哪"和"哪个已经是当前项"。
///
/// - [RemoteFocusStyle.ring]：按钮、胶囊、列表项；
/// - [RemoteFocusStyle.corners]：海报 —— 焦点只在封面上半部加淡色高光，
///   文字区不再盖任何渐变（0.8.35 及以前整卡黑色渐变会压住标题/副标题）。
enum RemoteFocusStyle { ring, corners }

/// 焦点圆角。海报与按钮统一，避免同一屏里出现两种圆角。
const double _focusRadius = 14;

class RemoteTarget extends StatefulWidget {
  const RemoteTarget({
    super.key,
    required this.child,
    required this.onPressed,
    this.focusNode,
    this.onFocus,
    this.autofocus = false,
    this.selected = false,
    this.label,
    this.accent,
    this.focusStyle = RemoteFocusStyle.ring,
  });

  /// 焦点样式额外占用的布局空间（0.8.9 起为 0）。
  ///
  /// 焦点装饰不再外扩、也不再放大，所以不需要预留空间。常量保留是为了
  /// 让 [DramaTile.extentFor] / 电视海报行的高度反算不必分版本判断，
  /// 读到 0 即为"按内容实际尺寸算"。
  static const double chrome = 0;

  final Widget child;
  final VoidCallback? onPressed;
  final FocusNode? focusNode;
  final VoidCallback? onFocus;
  final bool autofocus;
  final bool selected;
  final String? label;

  /// 焦点装饰画法，默认 [RemoteFocusStyle.ring]。
  final RemoteFocusStyle focusStyle;

  /// 焦点色覆盖（0.8.2）。
  ///
  /// 播放页的弹层是**深色自定义主题**（底色 #191A20、主色 #FF765F），
  /// 直接用 `colorScheme.primaryContainer` 会出现一块蓝色底，和橙色 UI 打架。
  /// 传入 accent 后，焦点描边/外发光/焦点底都用这个色系推导。
  final Color? accent;

  @override
  State<RemoteTarget> createState() => _RemoteTargetState();
}

class _RemoteTargetState extends State<RemoteTarget> {
  bool _focused = false;

  @override
  Widget build(BuildContext context) {
    final colors = Theme.of(context).colorScheme;
    final accent = widget.accent ?? colors.primary;
    final ring = widget.focusStyle == RemoteFocusStyle.ring;
    // 0.8.36：焦点（待选）与选中彻底分开，见 [RemoteFocusStyle] 注释。
    // - 描边只表示"光标停在这里"，选中态不再画描边；
    // - 选中态用实心淡底 + 左侧指示条表达"这一项已经是当前的"；
    // - 海报的文字区不盖任何渐变，避免焦点框/遮罩压住标题、副标题。
    final focused = _focused;
    final selected = widget.selected;
    final borderColor = focused ? accent : Colors.transparent;
    const borderWidth = 2.5;
    final fill = ring
        ? (selected
              ? (widget.accent != null
                    ? accent.withValues(alpha: .24)
                    : colors.primaryContainer)
              : focused
                  ? (widget.accent != null
                        ? accent.withValues(alpha: .10)
                        : colors.primaryContainer.withValues(alpha: .5))
                  : Colors.transparent)
        : Colors.transparent;
    return FocusableActionDetector(
      focusNode: widget.focusNode,
      autofocus: widget.autofocus,
      enabled: widget.onPressed != null,
      shortcuts: const <ShortcutActivator, Intent>{
        SingleActivator(LogicalKeyboardKey.select, includeRepeats: false):
            ActivateIntent(),
        SingleActivator(LogicalKeyboardKey.enter, includeRepeats: false):
            ActivateIntent(),
        SingleActivator(LogicalKeyboardKey.numpadEnter, includeRepeats: false):
            ActivateIntent(),
        SingleActivator(LogicalKeyboardKey.gameButtonA, includeRepeats: false):
            ActivateIntent(),
      },
      actions: {
        ActivateIntent: CallbackAction<ActivateIntent>(
          onInvoke: (_) {
            widget.onPressed?.call();
            return null;
          },
        ),
      },
      onFocusChange: (focused) {
        if (mounted) {
          setState(() => _focused = focused);
        }
        if (focused) {
          widget.onFocus?.call();
          WidgetsBinding.instance.addPostFrameCallback((_) {
            if (mounted && _focused) _revealFocused(context);
          });
        }
      },
      child: Semantics(
        button: true,
        enabled: widget.onPressed != null,
        focused: _focused,
        label: widget.label,
        child: MouseRegion(
          cursor: widget.onPressed == null
              ? SystemMouseCursors.basic
              : SystemMouseCursors.click,
          child: GestureDetector(
            behavior: HitTestBehavior.opaque,
            onTap: widget.onPressed,
            child: AnimatedContainer(
              duration: const Duration(milliseconds: 140),
              curve: Curves.easeOut,
              decoration: BoxDecoration(
                color: fill,
                borderRadius: BorderRadius.circular(_focusRadius),
              ),
              // 画在内容之上、且在自身矩形之内：不会被父级裁剪，也不会
              // 因为描边而让内容位移（foregroundDecoration 不参与布局）。
              foregroundDecoration: BoxDecoration(
                borderRadius: BorderRadius.circular(_focusRadius),
                border: Border.all(color: borderColor, width: borderWidth),
              ),
              child: Stack(
                fit: StackFit.passthrough,
                // 装饰全部落在自身矩形内，禁止裁切没有意义，但保留 none
                // 以免以后有人往这一层加外扩装饰时被静默切掉。
                clipBehavior: Clip.none,
                children: [
                  ExcludeFocus(child: widget.child),
                  // 选中指示条：胶囊/按钮类才画。海报的选中态由 DramaTile 自带的
                  // 勾选角标表达，这里不重复装饰，避免两张标记叠在一起。
                  if (ring && selected)
                    Positioned(
                      left: 4,
                      top: 8,
                      bottom: 8,
                      width: 4,
                      child: IgnorePointer(
                        child: DecoratedBox(
                          decoration: BoxDecoration(
                            color: accent,
                            borderRadius: BorderRadius.circular(2),
                          ),
                        ),
                      ),
                    ),
                  // 海报焦点高光：限制在封面上半部，绝不盖到下方标题/副标题。
                  // 0.8.35 及以前用的是 Positioned.fill 的整卡黑色渐变，
                  // 焦点一移到海报上文字就被压暗，正是"选择框挡住文字"的来源。
                  if (!ring && focused)
                    Positioned(
                      left: 0,
                      right: 0,
                      top: 0,
                      height: 56,
                      child: IgnorePointer(
                        child: DecoratedBox(
                          decoration: BoxDecoration(
                            borderRadius: const BorderRadius.vertical(
                              top: Radius.circular(_focusRadius),
                            ),
                            gradient: LinearGradient(
                              begin: Alignment.topCenter,
                              end: Alignment.bottomCenter,
                              colors: [
                                accent.withValues(alpha: .20),
                                Colors.transparent,
                              ],
                            ),
                          ),
                        ),
                      ),
                    ),
                ],
              ),
            ),
          ),
        ),
      ),
    );
  }
}

class RemoteButton extends StatelessWidget {
  const RemoteButton({
    super.key,
    required this.label,
    required this.onPressed,
    this.icon,
    this.selected = false,
    this.autofocus = false,
    this.focusNode,
  });
  final String label;
  final VoidCallback? onPressed;
  final IconData? icon;
  final bool selected;
  final bool autofocus;
  final FocusNode? focusNode;

  @override
  Widget build(BuildContext context) => RemoteTarget(
    onPressed: onPressed,
    selected: selected,
    autofocus: autofocus,
    focusNode: focusNode,
    label: label,
    child: Padding(
      padding: const EdgeInsets.symmetric(horizontal: 10, vertical: 7),
      child: Row(
        mainAxisSize: MainAxisSize.min,
        children: [
          if (icon != null) ...[
            Icon(
              icon,
              size: 18,
              color: selected ? Theme.of(context).colorScheme.primary : null,
            ),
            const SizedBox(width: 7),
          ],
          Text(
            label,
            maxLines: 1,
            overflow: TextOverflow.ellipsis,
            style: TextStyle(
              fontSize: 15,
              // 选中项加粗 + 主色文字：远距离也能和"只是光标停在上面"区分开。
              fontWeight: selected ? FontWeight.w800 : FontWeight.w500,
              color: onPressed == null
                  ? Theme.of(context).disabledColor
                  : selected
                      ? Theme.of(context).colorScheme.primary
                      : Theme.of(context).colorScheme.onSurface,
            ),
          ),
        ],
      ),
    ),
  );
}

/// 电视端的「选项列表」对话框（0.8.2）。
///
/// 用来替代 `PopupMenuButton`：后者的弹出菜单在电视上贴边、无焦点环，
/// 遥控器很难看清停在哪一项，也无法用方向键稳定导航。
///
/// 每行都是可聚焦的 [RemoteTarget]，按确定回传对应的值；
/// 按返回键由 `DismissIntent` 关闭对话框并回传 null。
class RemoteOptionSheet extends StatelessWidget {
  const RemoteOptionSheet({
    super.key,
    required this.title,
    required this.options,
    this.keyPrefix = 'option',
    this.cancelLabel = '取消',
  });

  final String title;

  /// (回传值, 显示文案, 是否可用)
  final List<(String, String, bool)> options;
  final String keyPrefix;
  final String? cancelLabel;

  @override
  Widget build(BuildContext context) {
    final colors = Theme.of(context).colorScheme;
    final firstEnabled = options.indexWhere((option) => option.$3);
    return Container(
      padding: const EdgeInsets.fromLTRB(24, 20, 24, 18),
      decoration: BoxDecoration(
        color: colors.surface,
        borderRadius: BorderRadius.circular(24),
        border: Border.all(
          color: colors.outlineVariant.withValues(alpha: .8),
          width: 1,
        ),
        boxShadow: [
          BoxShadow(
            color: Colors.black.withValues(alpha: .45),
            blurRadius: 32,
            spreadRadius: 4,
          ),
        ],
      ),
      child: Column(
        mainAxisSize: MainAxisSize.min,
        crossAxisAlignment: CrossAxisAlignment.stretch,
        children: [
          Text(
            title,
            maxLines: 1,
            overflow: TextOverflow.ellipsis,
            style: const TextStyle(fontSize: 19, fontWeight: FontWeight.w800),
          ),
          const SizedBox(height: 12),
          for (var index = 0; index < options.length; index++)
            Padding(
              padding: const EdgeInsets.only(bottom: 8),
              child: RemoteTarget(
                key: ValueKey('$keyPrefix-${options[index].$1}'),
                autofocus: index == firstEnabled,
                onPressed: options[index].$3
                    ? () => Navigator.of(context).pop(options[index].$1)
                    : null,
                label: options[index].$2,
                child: Container(
                  height: 42,
                  alignment: Alignment.centerLeft,
                  padding: const EdgeInsets.symmetric(horizontal: 14),
                  decoration: BoxDecoration(
                    color: colors.surfaceContainerHighest,
                    borderRadius: BorderRadius.circular(10),
                    border: Border.all(color: colors.outlineVariant, width: 1),
                  ),
                  child: Text(
                    options[index].$2,
                    maxLines: 1,
                    overflow: TextOverflow.ellipsis,
                    style: TextStyle(
                      fontSize: 15,
                      fontWeight: FontWeight.w600,
                      color: options[index].$3
                          ? colors.onSurface
                          : colors.onSurfaceVariant.withValues(alpha: .5),
                    ),
                  ),
                ),
              ),
            ),
          if (cancelLabel != null) ...[
            const SizedBox(height: 2),
            RemoteTarget(
              key: ValueKey('$keyPrefix-cancel'),
              onPressed: () => Navigator.of(context).pop(),
              label: cancelLabel!,
              child: Container(
                height: 42,
                alignment: Alignment.center,
                decoration: BoxDecoration(
                  borderRadius: BorderRadius.circular(10),
                  border: Border.all(color: colors.outlineVariant, width: 1),
                ),
                child: Text(
                  cancelLabel!,
                  style: TextStyle(
                    fontSize: 15,
                    color: colors.onSurfaceVariant,
                  ),
                ),
              ),
            ),
          ],
        ],
      ),
    );
  }
}

class RemoteGrid extends StatefulWidget {
  const RemoteGrid({
    super.key,
    required this.itemKeys,
    required this.columns,
    required this.itemExtent,
    required this.itemBuilder,
    this.controller,
    this.spacing = 14,
    this.padding = const EdgeInsets.all(18),
    this.footer,
    this.initialIndex = 0,
    this.autofocus = false,
  });
  final List<String> itemKeys;
  final int columns;
  final double itemExtent;
  final double spacing;
  final EdgeInsets padding;
  final ScrollController? controller;
  final Widget? footer;
  final int initialIndex;
  final bool autofocus;
  final Widget Function(BuildContext, int, FocusNode, VoidCallback) itemBuilder;

  @override
  State<RemoteGrid> createState() => _RemoteGridState();
}

class _RemoteGridState extends State<RemoteGrid> {
  final _ownScroll = ScrollController();
  final _nodes = <String, FocusNode>{};
  String? _focused;
  String? _target;
  int _generation = 0;
  ScrollController get _scroll => widget.controller ?? _ownScroll;

  FocusNode _node(int index) => _nodes.putIfAbsent(
    widget.itemKeys[index],
    () => FocusNode(debugLabel: 'remote-${widget.itemKeys[index]}'),
  );

  @override
  void initState() {
    super.initState();
    if (widget.autofocus) {
      WidgetsBinding.instance.addPostFrameCallback((_) {
        if (mounted && widget.itemKeys.isNotEmpty) {
          _focusAt(widget.initialIndex.clamp(0, widget.itemKeys.length - 1));
        }
      });
    }
  }

  void _focusAt(int index) {
    final generation = ++_generation;
    _target = widget.itemKeys[index];
    final node = _node(index);
    if (node.context != null) {
      node.requestFocus();
      _target = null;
      return;
    }
    if (_scroll.hasClients) {
      final top =
          widget.padding.top +
          (index ~/ widget.columns) * (widget.itemExtent + widget.spacing);
      final offset = top < _scroll.offset
          ? top
          : top + widget.itemExtent - _scroll.position.viewportDimension;
      _scroll.jumpTo(offset.clamp(0.0, _scroll.position.maxScrollExtent));
    }
    WidgetsBinding.instance.addPostFrameCallback((_) {
      if (mounted && generation == _generation && node.context != null) {
        node.requestFocus();
        _target = null;
      }
    });
  }

  KeyEventResult _key(FocusNode node, KeyEvent event) {
    if (event is! KeyDownEvent && event is! KeyRepeatEvent) {
      return KeyEventResult.ignored;
    }
    if (_focused == null || !(_nodes[_focused]?.hasFocus ?? false)) {
      return KeyEventResult.ignored;
    }
    final index = widget.itemKeys.indexOf(_target ?? _focused!);
    if (index < 0) return KeyEventResult.ignored;
    final key = event.logicalKey;
    final int next;
    if (key == LogicalKeyboardKey.arrowDown) {
      if (index ~/ widget.columns ==
          (widget.itemKeys.length - 1) ~/ widget.columns) {
        return KeyEventResult.ignored;
      }
      next = (index + widget.columns).clamp(0, widget.itemKeys.length - 1);
    } else if (key == LogicalKeyboardKey.arrowUp) {
      next = index - widget.columns;
    } else if (key == LogicalKeyboardKey.arrowRight) {
      if (index % widget.columns == widget.columns - 1 ||
          index == widget.itemKeys.length - 1) {
        return KeyEventResult.handled;
      }
      next = index + 1;
    } else if (key == LogicalKeyboardKey.arrowLeft) {
      if (index % widget.columns == 0) return KeyEventResult.ignored;
      next = index - 1;
    } else {
      return KeyEventResult.ignored;
    }
    if (next < 0 || next >= widget.itemKeys.length) {
      return KeyEventResult.ignored;
    }
    _focusAt(next);
    return KeyEventResult.handled;
  }

  @override
  void didUpdateWidget(covariant RemoteGrid oldWidget) {
    super.didUpdateWidget(oldWidget);
    final removed = _nodes.keys
        .where((key) => !widget.itemKeys.contains(key))
        .toList();
    final restore = removed.any((key) => _nodes[key]!.hasFocus);
    final index = oldWidget.itemKeys.indexOf(_focused ?? '');
    for (final key in removed) {
      _nodes.remove(key)?.dispose();
    }
    if (_focused != null && !widget.itemKeys.contains(_focused)) {
      _focused = null;
      _target = null;
      _generation++;
    }
    if (restore && widget.itemKeys.isNotEmpty) {
      WidgetsBinding.instance.addPostFrameCallback((_) {
        if (mounted && widget.itemKeys.isNotEmpty) {
          _focusAt(index.clamp(0, widget.itemKeys.length - 1));
        }
      });
    }
  }

  @override
  void dispose() {
    _generation++;
    for (final node in _nodes.values) {
      node.dispose();
    }
    _ownScroll.dispose();
    super.dispose();
  }

  @override
  Widget build(BuildContext context) => Focus(
    canRequestFocus: false,
    skipTraversal: true,
    onKeyEvent: _key,
    child: CustomScrollView(
      controller: _scroll,
      slivers: [
        SliverPadding(
          padding: widget.padding,
          sliver: SliverGrid(
            gridDelegate: SliverGridDelegateWithFixedCrossAxisCount(
              crossAxisCount: widget.columns,
              mainAxisExtent: widget.itemExtent,
              crossAxisSpacing: widget.spacing,
              mainAxisSpacing: widget.spacing,
            ),
            delegate: SliverChildBuilderDelegate(
              (context, index) =>
                  widget.itemBuilder(context, index, _node(index), () {
                    _focused = widget.itemKeys[index];
                  }),
              childCount: widget.itemKeys.length,
            ),
          ),
        ),
        if (widget.footer != null) SliverToBoxAdapter(child: widget.footer),
      ],
    ),
  );
}

class RemoteEpisodeButton extends StatelessWidget {
  const RemoteEpisodeButton({
    super.key,
    required this.number,
    required this.onPressed,
    this.vip = false,
    this.current = false,
    this.focusNode,
    this.onFocus,
  });
  final int number;
  final bool vip;
  final bool current;
  final VoidCallback onPressed;
  final FocusNode? focusNode;
  final VoidCallback? onFocus;

  @override
  Widget build(BuildContext context) => RemoteTarget(
    focusNode: focusNode,
    onFocus: onFocus,
    selected: current,
    onPressed: onPressed,
    label: '第 $number 集${vip ? '，VIP 试看' : ''}',
    child: Center(
      child: Row(
        mainAxisSize: MainAxisSize.min,
        children: [
          Flexible(
            child: Text(
              '$number',
              maxLines: 1,
              overflow: TextOverflow.ellipsis,
              style: const TextStyle(fontSize: 16),
            ),
          ),
          if (vip) ...[
            const SizedBox(width: 3),
            Icon(
              Icons.workspace_premium_rounded,
              color: Theme.of(context).colorScheme.tertiary,
              size: 14,
            ),
          ],
        ],
      ),
    ),
  );
}

/// 电视端搜索对话框（0.8.0 引入，0.8.3 重做）。
///
/// 0.8.0 版本只有一个 `autofocus` 的输入框 + 最近搜索，问题是：
/// 1. 焦点一进来就落在 `TextField` 上，没有输入法的盒子会**卡死在输入框**里；
/// 2. 没有输入法就只能搜"最近搜索"里已有的词，等于搜不了新剧。
///
/// 0.8.3 改成三条路并存：
/// - 屏幕键盘（[TvSearchKeyboard]）：只用遥控器就能打字，且是默认焦点；
/// - 输入框保留：有输入法的设备点一下照样用 IME；
/// - 热门搜索：直接从当前剧库取片名，无输入法也能一键搜到正在看的剧。
/// 电视搜索提交结果（0.9.5）：关键词 + 搜索方式（'remote' / 'local'）。
class TelevisionSearchSubmission {
  const TelevisionSearchSubmission(this.query, this.mode);
  final String query;
  final String mode;
}

class TelevisionSearchDialog extends StatefulWidget {
  const TelevisionSearchDialog({
    super.key,
    required this.initialValue,
    required this.title,
    this.searchMode = 'remote',
    this.suggestions,
    this.recentSearches = const [],
    this.hotSearches = const [],
    this.onCancel,
  });

  final Future<List<String>> Function(String)? suggestions;
  final List<String> recentSearches;

  /// 热门搜索词（0.8.3）。调用方传当前剧库里的片名，
  /// 这样"热门"是**真的有货**的词，而不是写死的营销词。
  final List<String> hotSearches;
  final VoidCallback? onCancel;
  final String initialValue;
  final String title;

  /// 当前搜索方式（0.9.5）：'remote' 远程优先 / 'local' 仅本地缓存。
  final String searchMode;

  @override
  State<TelevisionSearchDialog> createState() => _TelevisionSearchDialogState();
}

class _TelevisionSearchDialogState extends State<TelevisionSearchDialog> {
  late final _controller = TextEditingController(text: widget.initialValue);
  late String _mode = widget.searchMode == 'local' ? 'local' : 'remote';

  @override
  void dispose() {
    _controller.dispose();
    super.dispose();
  }

  /// 最近搜索在前、热门在后，去重后最多 10 个。
  List<String> get _keywords {
    final seen = <String>{};
    final result = <String>[];
    for (final word in [...widget.recentSearches, ...widget.hotSearches]) {
      final trimmed = word.trim();
      if (trimmed.isEmpty || !seen.add(trimmed)) continue;
      result.add(trimmed);
      if (result.length >= 10) break;
    }
    return result;
  }

  void _setText(String text) {
    _controller.value = TextEditingValue(
      text: text,
      selection: TextSelection.collapsed(offset: text.length),
    );
    // 重建一次，让输入框右侧的「清空 / 搜索」图标跟随文本变化。
    setState(() {});
  }

  void _append(String char) {
    // 60 字上限：够长，又能挡住误触长按把缓冲区打爆。
    if (_controller.text.length >= 60) return;
    _setText('${_controller.text}$char');
  }

  void _backspace() {
    final text = _controller.text;
    if (text.isEmpty) return;
    _setText(text.substring(0, text.length - 1));
  }

  void _clear() => _setText('');

  void _submit() => Navigator.pop(
    context,
    TelevisionSearchSubmission(_controller.text.trim(), _mode),
  );

  Widget _modeButton(
    BuildContext context, {
    required Key key,
    required String label,
    required bool selected,
    required VoidCallback onPressed,
  }) {
    final colors = Theme.of(context).colorScheme;
    return RemoteTarget(
      key: key,
      selected: selected,
      label: label,
      onPressed: onPressed,
      child: Container(
        alignment: Alignment.center,
        padding: const EdgeInsets.symmetric(horizontal: 12, vertical: 9),
        decoration: BoxDecoration(
          color: selected
              ? colors.primaryContainer
              : colors.surfaceContainerHighest,
          borderRadius: BorderRadius.circular(8),
        ),
        child: Text(
          label,
          style: TextStyle(
            fontSize: 14,
            fontWeight: selected ? FontWeight.w700 : FontWeight.w500,
            color: selected ? colors.onPrimaryContainer : colors.onSurface,
          ),
        ),
      ),
    );
  }

  @override
  Widget build(BuildContext context) {
    final keywords = _keywords;
    final colors = Theme.of(context).colorScheme;
    return AlertDialog(
      // 电视过扫描：四周留够，避免对话框边缘被切掉。
      insetPadding: const EdgeInsets.symmetric(horizontal: 40, vertical: 20),
      title: Text(widget.title, style: const TextStyle(fontSize: 19)),
      content: SizedBox(
        width: 620,
        child: ConstrainedBox(
          // 720p 盒子也要放得下：内容超出时滚动，而不是撑破屏幕。
          constraints: BoxConstraints(
            maxHeight: MediaQuery.sizeOf(context).height * .74,
          ),
          child: SingleChildScrollView(
            child: Column(
              mainAxisSize: MainAxisSize.min,
              crossAxisAlignment: CrossAxisAlignment.stretch,
              children: [
                SearchInput(
                  // 关键改动：不再 autofocus。
                  // 焦点交给下面的屏幕键盘，没有输入法的盒子也不会卡在输入框里。
                  autofocus: false,
                  controller: _controller,
                  hint: '输入剧名，或拼音首字母（如 hjdnz）',
                  suggestions: widget.suggestions,
                  onCancel: widget.onCancel,
                  onChanged: (value) => setState(() {}),
                  onSearch: (value) => Navigator.pop(
                    context,
                    TelevisionSearchSubmission(value, _mode),
                  ),
                ),
                const SizedBox(height: 10),
                // 搜索方式（0.9.5）：遥控器也能选远程 / 本地缓存。
                Row(
                  children: [
                    Expanded(
                      child: _modeButton(
                        context,
                        key: const ValueKey('tv-search-mode-remote'),
                        label: '远程搜索',
                        selected: _mode != 'local',
                        onPressed: () => setState(() => _mode = 'remote'),
                      ),
                    ),
                    const SizedBox(width: 8),
                    Expanded(
                      child: _modeButton(
                        context,
                        key: const ValueKey('tv-search-mode-local'),
                        label: '本地缓存',
                        selected: _mode == 'local',
                        onPressed: () => setState(() => _mode = 'local'),
                      ),
                    ),
                  ],
                ),
                const SizedBox(height: 6),
                Text(
                  _mode == 'local'
                      ? '本地缓存：只搜已下载的分片索引 / 本机剧库，不联网'
                      : '远程搜索：向站源在线搜索，大站源失败时回退本地缓存',
                  style: TextStyle(
                    fontSize: 12,
                    color: colors.onSurfaceVariant,
                  ),
                ),
                const SizedBox(height: 10),
                TvSearchKeyboard(
                  onCharacter: _append,
                  onBackspace: _backspace,
                  onClear: _clear,
                  onSubmit: _submit,
                ),
                const SizedBox(height: 8),
                Text(
                  // 遥控器打中文很痛苦，明确告诉用户可以用拼音首字母。
                  '支持拼音首字母：如「黄金大逆转」输入 hjdnz 即可',
                  style: TextStyle(
                    fontSize: 12,
                    color: colors.onSurfaceVariant,
                  ),
                ),
                if (keywords.isNotEmpty) ...[
                  const SizedBox(height: 12),
                  Text(
                    '热门搜索',
                    style: TextStyle(
                      fontSize: 13,
                      fontWeight: FontWeight.w700,
                      color: colors.onSurfaceVariant,
                    ),
                  ),
                  const SizedBox(height: 8),
                  Wrap(
                    spacing: 8,
                    runSpacing: 8,
                    children: [
                      for (final word in keywords)
                        RemoteTarget(
                          key: ValueKey('tv-hot-$word'),
                          onPressed: () => Navigator.pop(
                            context,
                            TelevisionSearchSubmission(word, _mode),
                          ),
                          label: '搜索 $word',
                          child: Container(
                            padding: const EdgeInsets.symmetric(
                              horizontal: 12,
                              vertical: 7,
                            ),
                            decoration: BoxDecoration(
                              color: colors.surfaceContainerHighest,
                              borderRadius: BorderRadius.circular(8),
                            ),
                            child: Text(
                              word,
                              maxLines: 1,
                              overflow: TextOverflow.ellipsis,
                              style: const TextStyle(fontSize: 14),
                            ),
                          ),
                        ),
                    ],
                  ),
                ],
              ],
            ),
          ),
        ),
      ),
      actions: [
        TextButton(
          onPressed: () => Navigator.pop(context),
          child: const Text('取消'),
        ),
        TextButton(
          onPressed: () =>
              Navigator.pop(context, TelevisionSearchSubmission('', _mode)),
          child: const Text('清空'),
        ),
        FilledButton(onPressed: _submit, child: const Text('搜索')),
      ],
    );
  }
}
