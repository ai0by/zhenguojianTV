import 'dart:async';

import 'package:flutter/material.dart';

import 'catalog_browser.dart' show categoryName;
import 'core_bridge.dart';
import 'models.dart';
import 'widgets.dart';

/// 发现页的一个「分类入口」（0.8.38）。
///
/// 用户原话："可以展示多个分类页，点击进去后就是这个分类的所有剧集"。所以
/// 这里存的不是"一排海报"，而是一个入口：名字 + 存量 + 前几部（只用来给
/// 卡片做背景），点一下就走 `_changeCategory` 进该分类的完整列表。
class DiscoverCategory {
  const DiscoverCategory({
    required this.id,
    required this.name,
    required this.count,
    required this.items,
  });

  /// 分类的**展示 id**（`category:真人剧` / `local:都市`）。
  final String id;
  final String name;

  /// 本地剧库里这个分类一共有多少部（从缓存里数出来的，不是站源报的）。
  final int count;

  /// 前几部，给卡片当背景用。
  final List<Drama> items;
}

/// 发现页顶部的「舞台」（0.8.38 第三版）。
///
/// 前两版是「四排横滑小卡」，用户否掉了两次，原话："你现在这种方式太古早"。
/// 这一版按主流视频 App 的首页重排成三段，三种完全不同的形状，靠节奏而不是
/// 靠横滑制造层次：
///
/// 1. [DiscoverBillboard] —— 热榜前 5 部，大图 + 简介 + 自动轮播；
/// 2. [DiscoverCategoryShelf] —— 分类入口宫格，点进去就是该分类的完整列表；
/// 3. [DiscoverFeatured] —— 图文混排：一排竖版海报 + 文字的信息行。
///
/// 数据全部来自本地剧库缓存，**一次网络请求都不发**（见 `_ensureStage`）。
class DiscoverStage extends StatelessWidget {
  const DiscoverStage({
    super.key,
    required this.billboard,
    required this.billboardLabel,
    required this.billboardStartRank,
    required this.categories,
    required this.featured,
    required this.repository,
    required this.onOpen,
    required this.onPlay,
    required this.onCategory,
    required this.onEditCategories,
    required this.onRefresh,
    this.active = true,
  });

  /// 热榜轮播的剧目（已按热度排好）。
  final List<Drama> billboard;

  /// 轮播角标的文案：`热榜` / `新上线` / `推荐`。
  ///
  /// 由调用方按"这个站源到底有没有榜单数据"决定——没有热度的源还挂「热榜」
  /// 就是在骗人（0.8.38 用户反馈）。
  final String billboardLabel;

  /// 角标编号从几开始（1 基）。点「换一批」换到第二批时是 6。
  final int billboardStartRank;
  final List<DiscoverCategory> categories;
  final List<Drama> featured;
  final AppRepository repository;
  final ValueChanged<Drama> onOpen;
  final ValueChanged<Drama> onPlay;
  final ValueChanged<DiscoverCategory> onCategory;
  final VoidCallback onEditCategories;

  /// 「换一批」：换一组轮播（也顺带按最新缓存重算整块舞台）。
  final VoidCallback onRefresh;

  /// 舞台末尾那条分隔线（原 `footerLabel`）0.8.40 搬到了 `home_screen`
  /// 的 sliver 里。原因：多选下载入口挂在那一行右侧，而舞台在搜索 /
  /// 选分类 / 推荐模式下不出现，跟着舞台走会让多选入口时有时无。
  /// 现在那条「全部剧集」标题行是常驻的。

  /// 发现页当前是否在前台（0.8.39 性能）：IndexedStack 里所有页都活着，
  /// 切到别的 tab 后轮播定时器还每 6 秒翻页 + 重建整块卡，纯属白烧。
  final bool active;

  @override
  Widget build(BuildContext context) {
    // 桌面上整屏铺开会把「一张海报 + 一段文字」拉成一条很宽的空白带，
    // 舞台限宽居中；下面的完整剧库网格仍然是整宽的。
    return Center(
      child: ConstrainedBox(
        constraints: const BoxConstraints(maxWidth: 860),
        child: Column(
          crossAxisAlignment: CrossAxisAlignment.start,
          children: [
            if (billboard.isNotEmpty)
              Padding(
                padding: const EdgeInsets.only(top: 8),
                child: DiscoverBillboard(
                  key: const ValueKey('discover-billboard'),
                  items: billboard,
                  label: billboardLabel,
                  startRank: billboardStartRank,
                  repository: repository,
                  onOpen: onOpen,
                  onPlay: onPlay,
                  onRefresh: onRefresh,
                  active: active,
                ),
              ),
            if (categories.isNotEmpty)
              DiscoverCategoryShelf(
                categories: categories,
                repository: repository,
                onTap: onCategory,
                onEdit: onEditCategories,
              ),
            if (featured.isNotEmpty)
              DiscoverFeatured(
                items: featured,
                repository: repository,
                onOpen: onOpen,
              ),
          ],
        ),
      ),
    );
  }
}

/// 热榜轮播：一张深色大卡装一部剧，6 秒自动翻页，也可以手滑。
///
/// 0.8.39 起窄屏和宽屏统一是"左边 2:3 竖版海报 + 右边文字"——短剧封面本来就
/// 是竖的，以前窄屏把整张图拉满压黑托字等于把素材横过来用。两种尺寸同一套
/// 结构，不再像更早那样桌面/手机两套横幅。
class DiscoverBillboard extends StatefulWidget {
  const DiscoverBillboard({
    super.key,
    required this.items,
    required this.label,
    required this.startRank,
    required this.repository,
    required this.onOpen,
    required this.onPlay,
    required this.onRefresh,
    this.active = true,
  });

  final List<Drama> items;

  /// 角标前缀，见 [DiscoverStage.billboardLabel]。
  final String label;

  /// 角标编号起点（1 基）。
  final int startRank;
  final AppRepository repository;
  final ValueChanged<Drama> onOpen;
  final ValueChanged<Drama> onPlay;

  /// 卡片右上角（窄屏）/ 右下角（宽屏）的「换一批」。
  final VoidCallback onRefresh;

  /// 发现页是否在前台；false 时停掉自动翻页定时器。
  final bool active;

  /// 自动翻页间隔：够看清简介，又不至于让人等。
  static const interval = Duration(seconds: 6);

  @override
  State<DiscoverBillboard> createState() => _DiscoverBillboardState();
}

class _DiscoverBillboardState extends State<DiscoverBillboard> {
  /// 无限轮播的起始页。
  ///
  /// 原来是有限 PageView + `animateToPage((index + 1) % length)`，翻到第 5 部
  /// 回到第 1 部时会从右往左快速倒退滑过 4 页，看着很别扭。改成把索引取模
  /// 的无限 PageView 后，永远只向前翻。基数取 1000 足够用户来回滑（没人会
  /// 手动滑一千页），也让 `startPage` 是个不太大的数。
  static const _loopBase = 1000;

  late final PageController _pages;
  Timer? _timer;
  int _index = 0;

  /// 「换一批」图标的旋转圈数（`AnimatedRotation.turns`）。
  double _spin = 0;

  /// 当前这批的第一页在虚拟索引里的位置（必须是 length 的倍数，
  /// 这样 `index % length` 才能从 0 开始）。
  int get _startPage =>
      widget.items.isEmpty ? 0 : _loopBase * widget.items.length;

  @override
  void initState() {
    super.initState();
    _pages = PageController(initialPage: _startPage);
    _arm();
  }

  @override
  void didUpdateWidget(covariant DiscoverBillboard oldWidget) {
    super.didUpdateWidget(oldWidget);
    // 切走 / 切回发现页：停表 / 续表。IndexedStack 里的非当前页仍在树里，
    // 不处理的话定时器每 6 秒还在翻页重建，白烧 CPU（0.8.39 性能）。
    if (oldWidget.active != widget.active) {
      if (widget.active) {
        _arm();
      } else {
        _timer?.cancel();
        _timer = null;
      }
    }
    final sameItems =
        oldWidget.items.length == widget.items.length &&
        (widget.items.isEmpty ||
            oldWidget.items.first.id == widget.items.first.id);
    if (sameItems) return;
    // 换了一批：回到这批的第一页（跳转是瞬时的，用户看到的就是"换了内容"）。
    _index = 0;
    if (_pages.hasClients) _pages.jumpToPage(_startPage);
    _arm();
  }

  /// 重新计时。用户手滑之后也要调一次，否则刚滑到第 3 页就立刻被自动翻走。
  void _arm() {
    _timer?.cancel();
    // 后台页 / 只有一部时不启动定时器。
    if (!widget.active || widget.items.length < 2) return;
    _timer = Timer.periodic(DiscoverBillboard.interval, (_) {
      if (!mounted || !_pages.hasClients || !widget.active) return;
      // 无限 PageView：永远向前翻一页，不会出现倒退。
      _pages.nextPage(
        duration: const Duration(milliseconds: 560),
        curve: Curves.easeInOutCubic,
      );
    });
  }

  @override
  void dispose() {
    _timer?.cancel();
    _pages.dispose();
    super.dispose();
  }

  /// 「换一批」：点了转一圈，同时把舞台数据换掉。
  ///
  /// 视觉圆底保持 32，但外面套 44 的透明触控区——32 的点击目标在手机上
  /// 太难点中（Material 建议至少 44）。
  Widget _refreshButton(BuildContext context) {
    return Tooltip(
      message: '换一批',
      child: SizedBox(
        width: 44,
        height: 44,
        child: Center(
          child: Material(
            color: Colors.black.withValues(alpha: .34),
            shape: const CircleBorder(),
            clipBehavior: Clip.antiAlias,
            child: InkWell(
              key: const ValueKey('discover-refresh'),
              onTap: () {
                setState(() => _spin += 1);
                widget.onRefresh();
              },
              child: SizedBox(
                width: 32,
                height: 32,
                child: Center(
                  child: AnimatedRotation(
                    turns: _spin,
                    duration: const Duration(milliseconds: 520),
                    curve: Curves.easeOutCubic,
                    child: Icon(
                      Icons.refresh_rounded,
                      size: 17,
                      color: Colors.white.withValues(alpha: .92),
                    ),
                  ),
                ),
              ),
            ),
          ),
        ),
      ),
    );
  }

  @override
  Widget build(BuildContext context) {
    return LayoutBuilder(
      builder: (context, constraints) {
        final width = constraints.maxWidth;
        final wide = width >= 720;
        // 0.8.39：短剧封面本来就是 2:3 竖版，轮播改成「竖版海报 + 文字」的
        // 横向卡片，高度只要容得下一张海报就够了，不再整屏铺满。
        // 桌面再给高一点（276）：258 时海报只有 156 宽，和右边 440 的文字列
        // 比显得头轻脚重，右侧也空得更多。
        final height = wide ? 276.0 : (width * .64).clamp(232.0, 248.0);
        return SizedBox(
          height: height,
          child: Stack(
            children: [
              // 不设 itemCount = 无限循环，索引取模成 0..length-1。
              PageView.builder(
                controller: _pages,
                onPageChanged: (index) {
                  final length = widget.items.length;
                  setState(() => _index = length == 0 ? 0 : index % length);
                  _arm();
                },
                itemBuilder: (context, index) {
                  final length = widget.items.length;
                  final real = length == 0 ? 0 : index % length;
                  return _slide(
                    context,
                    widget.items[real],
                    real,
                    height,
                    wide,
                  );
                },
              ),
              // 海报占了左边，指示点挪到卡片底部居中，才不会压在封面上。
              Positioned(
                left: 0,
                right: 0,
                bottom: 11,
                child: Center(child: _dots(context)),
              ),
              // 「换一批」的位置：手机窄屏放卡片右上角（0.10.2 用户反馈——
              // 原来挂右下角和指示点挤在底部一行，像单独占了一行，右上角
              // 在卡片里本来就是空的）；宽屏（TV/Windows 发现页）保持右下角。
              // 右上角圆底 32 距卡片顶 8，圆底到 y=40，正好在排名角标下一行
              // 标题（y≈42 起）之上，不会压字。
              if (wide)
                Positioned(right: 20, bottom: 3, child: _refreshButton(context))
              else
                Positioned(right: 20, top: 2, child: _refreshButton(context)),
            ],
          ),
        );
      },
    );
  }

  Widget _dots(BuildContext context) {
    if (widget.items.length < 2) return const SizedBox.shrink();
    final scheme = Theme.of(context).colorScheme;
    return Row(
      mainAxisSize: MainAxisSize.min,
      children: [
        for (var index = 0; index < widget.items.length; index++)
          AnimatedContainer(
            duration: const Duration(milliseconds: 240),
            curve: Curves.easeOut,
            margin: const EdgeInsets.only(right: 5),
            width: index == _index ? 16 : 5,
            height: 5,
            decoration: BoxDecoration(
              color: index == _index
                  ? scheme.primary
                  : Colors.white.withValues(alpha: .34),
              borderRadius: BorderRadius.circular(3),
            ),
          ),
      ],
    );
  }

  /// 0.8.39：整张卡就是「竖版海报 + 文字」，窄屏宽屏同一套结构，只有尺寸不同。
  /// 短剧封面本来就是竖的，以前窄屏把整张图拉满压字是在跟素材对着干。
  ///
  /// [wide] 必须由 `build` 的 `width >= 720` 传进来，不能再用
  /// `cardHeight > 240` 自己推：手机 390/412 宽时高度被 clamp 到 248，
  /// 会被误判成宽屏，440 定宽文字列直接把 334 宽的卡片撑溢出 252px
  /// （2027-01-01 修，discover_stage_test 的 390 宽用例全挂在这）。
  Widget _slide(
    BuildContext context,
    Drama drama,
    int index,
    double cardHeight,
    bool wide,
  ) {
    final compact = MediaQuery.sizeOf(context).width < 360;
    final radius = BorderRadius.circular(20);
    final posterHeight = cardHeight - 56;
    final posterWidth = posterHeight * 2 / 3;
    final intro = _intro(drama);
    return Padding(
      padding: const EdgeInsets.symmetric(horizontal: 16),
      child: Material(
        color: const Color(0xFF1A1C23),
        borderRadius: radius,
        clipBehavior: Clip.antiAlias,
        child: InkWell(
          key: ValueKey('billboard-${drama.id}'),
          onTap: () => widget.onOpen(drama),
          child: Padding(
            padding: const EdgeInsets.all(12),
            child: Row(
              crossAxisAlignment: CrossAxisAlignment.stretch,
              children: [
                // 桌面上把「海报 + 文字」这组整体居中，右侧才不是一大片空卡。
                if (wide) const Spacer(),
                // 刻意不用 `DramaCover`：它会画「共 N 集」角标和 VIP 标，
                // 竖版海报上会糊成一片；舞台里一张 `DramaCover` 都不出现，
                // 集成测试里「前 N 张海报同一行」的断言才不会被打乱。
                Align(
                  alignment: Alignment.topCenter,
                  child: SizedBox(
                    width: posterWidth,
                    height: posterHeight,
                    child: DecoratedBox(
                      decoration: BoxDecoration(
                        borderRadius: BorderRadius.circular(12),
                        boxShadow: [
                          BoxShadow(
                            color: Colors.black.withValues(alpha: .5),
                            blurRadius: 16,
                            offset: const Offset(0, 5),
                          ),
                        ],
                      ),
                      child: ClipRRect(
                        borderRadius: BorderRadius.circular(12),
                        child: _StageBackdrop(
                          drama: drama,
                          repository: widget.repository,
                        ),
                      ),
                    ),
                  ),
                ),
                SizedBox(width: wide ? 18 : 13),
                Flexible(
                  // 必须在 Row 里占一份有界宽度，否则窄屏上文字会按无界宽度
                  // 排版，直接溢出几十像素。宽屏时 flex 必须为 0：否则它会
                  // 和两个 Spacer 平分剩余宽度，440 的定宽被压成 218。
                  flex: wide ? 0 : 1,
                  child: ConstrainedBox(
                    constraints: BoxConstraints(
                      // 宽屏给文字列定宽，才不会按内容收缩成一小条、把
                      // 「热度 60万」截成「热度 6…」。
                      minWidth: wide ? 440 : 0,
                      maxWidth: wide ? 440 : double.infinity,
                    ),
                    child: Column(
                      crossAxisAlignment: CrossAxisAlignment.start,
                      children: [
                        _rankPill(context, index),
                        SizedBox(height: wide ? 12 : 8),
                        Text(
                          drama.title,
                          maxLines: wide ? 2 : 1,
                          overflow: TextOverflow.ellipsis,
                          style: TextStyle(
                            color: Colors.white,
                            fontSize: wide ? 23 : (compact ? 15 : 16),
                            height: 1.15,
                            fontWeight: FontWeight.w800,
                            letterSpacing: -.4,
                          ),
                        ),
                        const SizedBox(height: 5),
                        // 窄屏文字区只有一百多宽，再塞「热度 60万」会被截成
                        // 「热度 6…」；热榜角标本身已经说明排序依据，这里只留
                        // 集数和分类。
                        _metaLine(
                          context,
                          drama,
                          wide ? 12 : 10.5,
                          .62,
                          showHeat: wide,
                        ),
                        if (intro.isNotEmpty) ...[
                          const SizedBox(height: 6),
                          Text(
                            intro,
                            maxLines: wide ? 3 : (compact ? 2 : 3),
                            overflow: TextOverflow.ellipsis,
                            style: TextStyle(
                              color: Colors.white.withValues(alpha: .5),
                              fontSize: wide ? 12 : 11.5,
                              height: 1.45,
                            ),
                          ),
                        ],
                        const Spacer(),
                        Row(
                          children: [
                            _playButton(drama),
                            const SizedBox(width: 9),
                            OutlinedButton(
                              key: ValueKey('billboard-detail-${drama.id}'),
                              onPressed: () => widget.onOpen(drama),
                              style: OutlinedButton.styleFrom(
                                foregroundColor: Colors.white.withValues(
                                  alpha: .88,
                                ),
                                side: BorderSide(
                                  color: Colors.white.withValues(alpha: .3),
                                ),
                                padding: EdgeInsets.zero,
                                minimumSize: const Size(56, 26),
                                tapTargetSize: MaterialTapTargetSize.shrinkWrap,
                                shape: RoundedRectangleBorder(
                                  borderRadius: BorderRadius.circular(10),
                                ),
                              ),
                              child: const Text(
                                '详情',
                                style: TextStyle(
                                  fontSize: 12.5,
                                  fontWeight: FontWeight.w700,
                                ),
                              ),
                            ),
                          ],
                        ),
                        // 底下这条留给指示点和「换一批」，别让按钮压上去。
                        const SizedBox(height: 32),
                      ],
                    ),
                  ),
                ),
                if (wide) const Spacer(),
              ],
            ),
          ),
        ),
      ),
    );
  }

  Widget _rankPill(BuildContext context, int index) {
    final scheme = Theme.of(context).colorScheme;
    return Container(
      padding: const EdgeInsets.fromLTRB(8, 3.5, 8, 3.5),
      decoration: BoxDecoration(
        color: scheme.primary.withValues(alpha: .22),
        borderRadius: BorderRadius.circular(7),
        border: Border.all(color: scheme.primary.withValues(alpha: .55)),
      ),
      child: Row(
        mainAxisSize: MainAxisSize.min,
        children: [
          Icon(
            Icons.local_fire_department_rounded,
            size: 13,
            color: scheme.primary,
          ),
          const SizedBox(width: 3),
          Text(
            '${widget.label} ${widget.startRank + index}',
            style: TextStyle(
              color: scheme.primary,
              fontSize: 10.5,
              fontWeight: FontWeight.w800,
              letterSpacing: .3,
            ),
          ),
        ],
      ),
    );
  }

  Widget _metaLine(
    BuildContext context,
    Drama drama,
    double size,
    double alpha, {
    bool showHeat = true,
  }) {
    final text = showHeat
        ? _meta(drama)
        : [
            SourceSite.byId(drama.source).name,
            if (drama.episodes > 0) '共 ${drama.episodes} 集',
            if (drama.category.trim().isNotEmpty) categoryName(drama.category),
          ].join('  ·  ');
    if (text.isEmpty) return const SizedBox.shrink();
    return Text(
      text,
      maxLines: 1,
      overflow: TextOverflow.ellipsis,
      style: TextStyle(
        color: Colors.white.withValues(alpha: alpha),
        fontSize: size,
      ),
    );
  }

  /// 播放按钮：`textStyle` 一律挂在 [Text] 上，不走 `styleFrom(textStyle:)`。
  ///
  /// 走 styleFrom 会把 label 的字体族顶掉，中文会渲染成一片空心方框（0.8.37
  /// 的「更多」「首页展示」就这么翻过车，靠 golden 出图才看出来）。
  Widget _playButton(Drama drama) {
    return FilledButton(
      key: ValueKey('billboard-play-${drama.id}'),
      onPressed: () => widget.onPlay(drama),
      style: FilledButton.styleFrom(
        padding: EdgeInsets.zero,
        minimumSize: const Size(56, 26),
        tapTargetSize: MaterialTapTargetSize.shrinkWrap,
        shape: RoundedRectangleBorder(borderRadius: BorderRadius.circular(11)),
      ),
      child: const Row(
        mainAxisSize: MainAxisSize.min,
        children: [
          Icon(Icons.play_arrow_rounded, size: 16),
          SizedBox(width: 3),
          Text(
            '播放',
            style: TextStyle(fontSize: 12, fontWeight: FontWeight.w700),
          ),
        ],
      ),
    );
  }
}

/// 分类入口宫格：手机 2 列、桌面 3 列，点一张进该分类的完整列表。
class DiscoverCategoryShelf extends StatelessWidget {
  const DiscoverCategoryShelf({
    super.key,
    required this.categories,
    required this.repository,
    required this.onTap,
    required this.onEdit,
  });

  final List<DiscoverCategory> categories;
  final AppRepository repository;
  final ValueChanged<DiscoverCategory> onTap;
  final VoidCallback onEdit;

  static const _gap = 10.0;
  static const _tileHeight = 74.0;

  @override
  Widget build(BuildContext context) {
    final scheme = Theme.of(context).colorScheme;
    return Column(
      crossAxisAlignment: CrossAxisAlignment.start,
      children: [
        _StageHeader(
          title: '分类',
          hint: '${categories.length} 个入口',
          action: Material(
            color: Colors.transparent,
            shape: const StadiumBorder(),
            clipBehavior: Clip.antiAlias,
            child: InkWell(
              key: const ValueKey('discover-edit-categories'),
              onTap: onEdit,
              child: Padding(
                padding: const EdgeInsets.fromLTRB(8, 4, 8, 4),
                child: Row(
                  mainAxisSize: MainAxisSize.min,
                  children: [
                    Icon(
                      Icons.tune_rounded,
                      size: 14,
                      color: scheme.onSurfaceVariant,
                    ),
                    const SizedBox(width: 4),
                    Text(
                      '调整',
                      style: TextStyle(
                        fontSize: 11.5,
                        fontWeight: FontWeight.w600,
                        color: scheme.onSurfaceVariant,
                      ),
                    ),
                  ],
                ),
              ),
            ),
          ),
        ),
        LayoutBuilder(
          builder: (context, constraints) {
            final columns = constraints.maxWidth >= 620 ? 3 : 2;
            final full = constraints.maxWidth - 32;
            final tile = (full - _gap * (columns - 1)) / columns;
            // 最后一行不满时均分整行宽度（出图复核发现的）：3 个入口排 2 列、
            // 5 个排 3 列都会在右下角留一块空格，看着像没排完。整行铺满之后
            // 视觉上才是一块完整的宫格。
            final count = categories.length;
            final rows = (count / columns).ceil();
            final lastCount = count - (rows - 1) * columns;
            final lastWidth = lastCount == columns
                ? tile
                : (full - _gap * (lastCount - 1)) / lastCount;
            final lastRowStart = (rows - 1) * columns;
            return Padding(
              padding: const EdgeInsets.symmetric(horizontal: 16),
              child: Wrap(
                spacing: _gap,
                runSpacing: _gap,
                children: [
                  for (var index = 0; index < count; index++)
                    SizedBox(
                      width: index >= lastRowStart ? lastWidth : tile,
                      height: _tileHeight,
                      child: _tile(context, categories[index]),
                    ),
                ],
              ),
            );
          },
        ),
      ],
    );
  }

  Widget _tile(BuildContext context, DiscoverCategory entry) {
    final scheme = Theme.of(context).colorScheme;
    final radius = BorderRadius.circular(14);
    return Material(
      color: scheme.surfaceContainerHigh,
      borderRadius: radius,
      clipBehavior: Clip.antiAlias,
      child: InkWell(
        key: ValueKey('discover-category-${entry.name}'),
        onTap: () => onTap(entry),
        child: Stack(
          fit: StackFit.expand,
          children: [
            if (entry.items.isNotEmpty)
              _StageBackdrop(
                drama: entry.items.first,
                repository: repository,
                dim: .32,
              ),
            const DecoratedBox(
              decoration: BoxDecoration(
                gradient: LinearGradient(
                  begin: Alignment.centerLeft,
                  end: Alignment.centerRight,
                  colors: [Color(0xB806070B), Color(0x5906070B)],
                ),
              ),
            ),
            Padding(
              padding: const EdgeInsets.fromLTRB(13, 0, 10, 0),
              child: Row(
                children: [
                  Expanded(
                    child: Column(
                      mainAxisSize: MainAxisSize.min,
                      crossAxisAlignment: CrossAxisAlignment.start,
                      children: [
                        Text(
                          entry.name,
                          maxLines: 1,
                          overflow: TextOverflow.ellipsis,
                          style: const TextStyle(
                            color: Colors.white,
                            fontSize: 14.5,
                            height: 1.1,
                            fontWeight: FontWeight.w800,
                          ),
                        ),
                        const SizedBox(height: 4),
                        Text(
                          // 用户勾了但本地还没缓存这一类的剧：给个入口文案，
                          // 别显示「0 部」像坏了一样。
                          entry.count > 0 ? '${entry.count} 部' : '去看看',
                          style: TextStyle(
                            color: Colors.white.withValues(alpha: .62),
                            fontSize: 11,
                          ),
                        ),
                      ],
                    ),
                  ),
                  Icon(
                    Icons.chevron_right_rounded,
                    size: 18,
                    color: Colors.white.withValues(alpha: .48),
                  ),
                ],
              ),
            ),
          ],
        ),
      ),
    );
  }
}

/// 图文混排：一整列「竖版海报 + 文字」，第一条是强调卡，后面是信息行。
///
/// 0.8.39：短剧封面是竖版的，上一版把第一张做成通栏横图，画面被拉成扁条，
/// 和剧集本身的样子对不上。现在连轮播带这里都用 2:3 竖版海报配文字，
/// 只是这一段的海报小一号、文字是深色排版，跟轮播那张深色大卡区分开。
class DiscoverFeatured extends StatelessWidget {
  const DiscoverFeatured({
    super.key,
    required this.items,
    required this.repository,
    required this.onOpen,
  });

  final List<Drama> items;
  final AppRepository repository;
  final ValueChanged<Drama> onOpen;

  @override
  Widget build(BuildContext context) {
    final scheme = Theme.of(context).colorScheme;
    return Column(
      crossAxisAlignment: CrossAxisAlignment.start,
      children: [
        const _StageHeader(title: '值得一看', hint: '挑一部开始'),
        Padding(
          padding: const EdgeInsets.symmetric(horizontal: 16),
          child: _lead(context, items.first),
        ),
        for (var index = 1; index < items.length; index++) ...[
          // 和行的文字左边缘对齐（16 外边距 + 76 海报 + 12 间距）。
          Padding(
            padding: const EdgeInsets.fromLTRB(104, 0, 16, 0),
            child: Container(
              height: 1,
              color: scheme.outlineVariant.withValues(alpha: .45),
            ),
          ),
          Padding(
            padding: const EdgeInsets.symmetric(horizontal: 16),
            child: _row(context, items[index]),
          ),
        ],
      ],
    );
  }

  /// 强调行：2:3 竖版海报 + 深色文字，配一张浅色底托住，
  /// 和上面那张深色轮播卡拉开层次（不是同一种卡片连着堆两遍）。
  Widget _lead(BuildContext context, Drama drama) {
    final scheme = Theme.of(context).colorScheme;
    final intro = _intro(drama);
    return Material(
      color: scheme.surfaceContainerLow,
      borderRadius: BorderRadius.circular(16),
      clipBehavior: Clip.antiAlias,
      child: InkWell(
        key: ValueKey('featured-lead-${drama.id}'),
        onTap: () => onOpen(drama),
        child: Padding(
          padding: const EdgeInsets.all(12),
          child: Row(
            crossAxisAlignment: CrossAxisAlignment.start,
            children: [
              SizedBox(
                width: 104,
                height: 156,
                child: ClipRRect(
                  borderRadius: BorderRadius.circular(11),
                  child: _StageBackdrop(drama: drama, repository: repository),
                ),
              ),
              const SizedBox(width: 14),
              Expanded(
                child: ConstrainedBox(
                  constraints: const BoxConstraints(maxWidth: 620),
                  child: SizedBox(
                    height: 156,
                    child: Column(
                      crossAxisAlignment: CrossAxisAlignment.start,
                      children: [
                        const SizedBox(height: 4),
                        Text(
                          drama.title,
                          maxLines: 2,
                          overflow: TextOverflow.ellipsis,
                          style: TextStyle(
                            fontSize: 17,
                            height: 1.2,
                            fontWeight: FontWeight.w800,
                            letterSpacing: -.3,
                            color: scheme.onSurface,
                          ),
                        ),
                        const SizedBox(height: 7),
                        Text(
                          _meta(drama),
                          maxLines: 1,
                          overflow: TextOverflow.ellipsis,
                          style: TextStyle(
                            fontSize: 11,
                            color: scheme.primary,
                            fontWeight: FontWeight.w600,
                          ),
                        ),
                        const SizedBox(height: 10),
                        Text(
                          intro.isEmpty ? '点开看看这部剧。' : intro,
                          maxLines: 4,
                          overflow: TextOverflow.ellipsis,
                          style: TextStyle(
                            fontSize: 12,
                            height: 1.5,
                            color: scheme.onSurfaceVariant,
                          ),
                        ),
                        const SizedBox(height: 10),
                        Row(
                          children: [
                            Text(
                              '查看详情',
                              style: TextStyle(
                                fontSize: 11.5,
                                fontWeight: FontWeight.w700,
                                color: scheme.primary,
                              ),
                            ),
                            Icon(
                              Icons.chevron_right_rounded,
                              size: 15,
                              color: scheme.primary,
                            ),
                          ],
                        ),
                        const SizedBox(height: 2),
                      ],
                    ),
                  ),
                ),
              ),
            ],
          ),
        ),
      ),
    );
  }

  /// 信息行：小一号的 2:3 竖版海报 + 标题 / 简介 / 元信息。
  Widget _row(BuildContext context, Drama drama) {
    final scheme = Theme.of(context).colorScheme;
    return InkWell(
      key: ValueKey('featured-row-${drama.id}'),
      borderRadius: BorderRadius.circular(12),
      onTap: () => onOpen(drama),
      child: Padding(
        padding: const EdgeInsets.symmetric(vertical: 12),
        child: Row(
          crossAxisAlignment: CrossAxisAlignment.start,
          children: [
            SizedBox(
              width: 76,
              height: 114,
              child: ClipRRect(
                borderRadius: BorderRadius.circular(10),
                child: _StageBackdrop(drama: drama, repository: repository),
              ),
            ),
            const SizedBox(width: 12),
            Expanded(
              child: Align(
                alignment: Alignment.topLeft,
                // 宽屏下不跟着整行拉满：一段话横跨 800px 没法读。
                child: ConstrainedBox(
                  constraints: const BoxConstraints(maxWidth: 620),
                  child: SizedBox(
                    height: 114,
                    child: Column(
                      crossAxisAlignment: CrossAxisAlignment.start,
                      children: [
                        Text(
                          drama.title,
                          maxLines: 2,
                          overflow: TextOverflow.ellipsis,
                          style: TextStyle(
                            fontSize: 14,
                            height: 1.25,
                            fontWeight: FontWeight.w700,
                            color: scheme.onSurface,
                          ),
                        ),
                        const SizedBox(height: 6),
                        Expanded(
                          child: Align(
                            alignment: Alignment.topLeft,
                            child: Text(
                              _intro(drama),
                              maxLines: 2,
                              overflow: TextOverflow.ellipsis,
                              style: TextStyle(
                                fontSize: 11.5,
                                height: 1.5,
                                color: scheme.onSurfaceVariant,
                              ),
                            ),
                          ),
                        ),
                        Text(
                          _meta(drama),
                          maxLines: 1,
                          overflow: TextOverflow.ellipsis,
                          style: TextStyle(
                            fontSize: 10.5,
                            color: scheme.onSurfaceVariant.withValues(
                              alpha: .8,
                            ),
                          ),
                        ),
                      ],
                    ),
                  ),
                ),
              ),
            ),
          ],
        ),
      ),
    );
  }
}

/// 段标题：标题 + 一句很轻的说明 + 可选的操作。
class _StageHeader extends StatelessWidget {
  const _StageHeader({required this.title, this.hint, this.action});

  final String title;
  final String? hint;
  final Widget? action;

  @override
  Widget build(BuildContext context) {
    final scheme = Theme.of(context).colorScheme;
    return Padding(
      padding: const EdgeInsets.fromLTRB(16, 24, 10, 12),
      child: Row(
        children: [
          Text(
            title,
            style: TextStyle(
              fontSize: 17,
              height: 1.1,
              fontWeight: FontWeight.w800,
              letterSpacing: -.3,
              color: scheme.onSurface,
            ),
          ),
          if (hint != null) ...[
            const SizedBox(width: 8),
            Expanded(
              child: Text(
                hint!,
                maxLines: 1,
                overflow: TextOverflow.ellipsis,
                style: TextStyle(
                  fontSize: 11,
                  color: scheme.onSurfaceVariant.withValues(alpha: .75),
                ),
              ),
            ),
          ] else
            const Spacer(),
          ?action,
        ],
      ),
    );
  }
}

/// 剧库标题行右侧的小动作胶囊（0.8.40）。
///
/// 尺寸和「调整」一致：图标 14 + 11.5 号字 + 半透明圆底，放在
/// 「全部剧集」这条分隔线右边，不抢标题的视觉重量。
class StageAction extends StatelessWidget {
  const StageAction({
    super.key,
    required this.icon,
    required this.label,
    required this.onTap,
  });

  final IconData icon;
  final String label;
  final VoidCallback onTap;

  @override
  Widget build(BuildContext context) {
    final scheme = Theme.of(context).colorScheme;
    return Material(
      color: Colors.transparent,
      shape: const StadiumBorder(),
      clipBehavior: Clip.antiAlias,
      child: InkWell(
        onTap: onTap,
        child: Padding(
          padding: const EdgeInsets.fromLTRB(8, 5, 9, 5),
          child: Row(
            mainAxisSize: MainAxisSize.min,
            children: [
              Icon(icon, size: 14, color: scheme.onSurfaceVariant),
              const SizedBox(width: 4),
              Text(
                label,
                style: TextStyle(
                  fontSize: 11.5,
                  fontWeight: FontWeight.w600,
                  color: scheme.onSurfaceVariant,
                ),
              ),
            ],
          ),
        ),
      ),
    );
  }
}

/// 海报铺满父容器，可选再压一层黑。
///
/// 不走 [DramaCover]：它会在封面底部画「共 N 集」和 VIP 角标，铺满整块当背景
/// 时这些角标会跑到卡片中间。这里只要图，文字由调用方自己摆。
class _StageBackdrop extends StatelessWidget {
  const _StageBackdrop({
    required this.drama,
    required this.repository,
    this.dim = 0,
  });

  final Drama drama;
  final AppRepository repository;

  /// 额外压黑的程度（0 表示不压）。
  final double dim;

  @override
  Widget build(BuildContext context) {
    // 占位底色固定用深色，不跟主题走：这一层上面压的是白字，浅色主题下用
    // `surfaceContainerHigh` 会变成"白字压浅灰"，海报没加载出来时整块不可读。
    final placeholder = DecoratedBox(
      decoration: BoxDecoration(
        gradient: LinearGradient(
          begin: Alignment.topLeft,
          end: Alignment.bottomRight,
          colors: [Color(0xFF2B2E38), Color(0xFF14161B)],
        ),
      ),
    );
    return Stack(
      fit: StackFit.expand,
      children: [
        placeholder,
        if (!DramaCover.imagesDisabled && drama.id.isNotEmpty)
          CachedCoverImage(
            drama: drama,
            repository: repository,
            placeholder: placeholder,
          ),
        if (dim > 0) ColoredBox(color: Colors.black.withValues(alpha: dim)),
      ],
    );
  }
}

String _intro(Drama drama) =>
    drama.description.replaceAll(RegExp(r'\s+'), ' ').trim();

String _meta(Drama drama) => [
  if (drama.episodes > 0) '共 ${drama.episodes} 集',
  if (drama.category.trim().isNotEmpty) categoryName(drama.category),
  if (drama.heat.trim().isNotEmpty) '热度 ${drama.heat.trim()}',
].join('  ·  ');

/// 「首页展示分类」多选面板（0.8.38）。
///
/// 用户原话："可以按照分类选择首页展示的内容，支持多选"。勾上的分类会变成
/// 发现页的分类入口，点「完成」回传一组**分类展示名**（存进
/// `LocalStore.discoverSections`）。
///
/// 为什么不存 id：分类 id 带站源前缀（`category:真人剧` / `local:都市`），
/// 换站源后同一批名字还在，id 全变了。存名字才能在换源后继续匹配上。
class SectionPickerSheet extends StatefulWidget {
  const SectionPickerSheet({
    super.key,
    required this.categories,
    required this.initial,
  });

  final List<CatalogCategory> categories;

  /// 当前已勾选的分类名。
  final Set<String> initial;

  /// 最多勾几个：手机 2 列、桌面 3 列，6 个正好两整行；再多就要往下翻半天
  /// 才看到剧库，反而不好用。
  static const maxPicks = 6;

  @override
  State<SectionPickerSheet> createState() => _SectionPickerSheetState();
}

class _SectionPickerSheetState extends State<SectionPickerSheet> {
  late final Set<String> _picked = {...widget.initial};

  void _toggle(String name) {
    setState(() {
      if (_picked.contains(name)) {
        _picked.remove(name);
      } else if (_picked.length < SectionPickerSheet.maxPicks) {
        _picked.add(name);
      }
    });
  }

  @override
  Widget build(BuildContext context) {
    final scheme = Theme.of(context).colorScheme;
    final maxHeight = MediaQuery.sizeOf(context).height * .72;
    final full = _picked.length >= SectionPickerSheet.maxPicks;
    return ConstrainedBox(
      constraints: BoxConstraints(maxHeight: maxHeight),
      child: Column(
        mainAxisSize: MainAxisSize.min,
        children: [
          Padding(
            padding: const EdgeInsets.fromLTRB(20, 0, 12, 2),
            child: Row(
              children: [
                Text(
                  '首页展示分类',
                  style: TextStyle(
                    fontSize: 16,
                    fontWeight: FontWeight.w700,
                    color: scheme.onSurface,
                  ),
                ),
                const Spacer(),
                Text(
                  '${_picked.length}/${SectionPickerSheet.maxPicks}',
                  key: const ValueKey('section-picker-count'),
                  style: TextStyle(
                    fontSize: 12,
                    color: scheme.onSurfaceVariant,
                  ),
                ),
              ],
            ),
          ),
          Padding(
            padding: const EdgeInsets.fromLTRB(20, 0, 20, 6),
            child: Align(
              alignment: Alignment.centerLeft,
              child: Text(
                '勾选的分类会做成发现页顶部的入口；一个都不勾就自动随机挑 6 个。',
                style: TextStyle(
                  fontSize: 12,
                  height: 1.35,
                  color: scheme.onSurfaceVariant,
                ),
              ),
            ),
          ),
          const Divider(height: 1),
          Flexible(
            child: SingleChildScrollView(
              key: const ValueKey('section-picker-list'),
              padding: const EdgeInsets.fromLTRB(16, 14, 16, 16),
              child: Wrap(
                spacing: 8,
                runSpacing: 8,
                children: [
                  for (final entry in widget.categories)
                    _chip(scheme, entry, full: full),
                ],
              ),
            ),
          ),
          const Divider(height: 1),
          SafeArea(
            top: false,
            child: Padding(
              padding: const EdgeInsets.fromLTRB(16, 10, 16, 10),
              child: Row(
                children: [
                  TextButton(
                    key: const ValueKey('section-picker-reset'),
                    onPressed: () => setState(_picked.clear),
                    child: const Text('清空'),
                  ),
                  const Spacer(),
                  FilledButton(
                    key: const ValueKey('section-picker-done'),
                    onPressed: () => Navigator.of(context).pop(_picked),
                    child: const Text('完成'),
                  ),
                ],
              ),
            ),
          ),
        ],
      ),
    );
  }

  Widget _chip(
    ColorScheme scheme,
    CatalogCategory entry, {
    required bool full,
  }) {
    final selected = _picked.contains(entry.name);
    // 选满之后没选中的置灰：点了没反应比"点了偷偷忽略"更诚实。
    final enabled = selected || !full;
    return FilterChip(
      key: ValueKey('section-pick-${entry.name}'),
      label: Text(entry.name),
      selected: selected,
      showCheckmark: true,
      checkmarkColor: scheme.primary,
      visualDensity: VisualDensity.compact,
      materialTapTargetSize: MaterialTapTargetSize.shrinkWrap,
      shape: const StadiumBorder(),
      side: BorderSide(
        color: selected ? Colors.transparent : scheme.outlineVariant,
      ),
      backgroundColor: Colors.transparent,
      selectedColor: scheme.primary.withValues(alpha: .16),
      labelStyle: TextStyle(
        fontSize: 13,
        fontWeight: selected ? FontWeight.w700 : FontWeight.w500,
        color: !enabled
            ? scheme.onSurfaceVariant.withValues(alpha: .4)
            : selected
            ? scheme.primary
            : scheme.onSurfaceVariant,
      ),
      onSelected: enabled ? (_) => _toggle(entry.name) : null,
    );
  }
}
