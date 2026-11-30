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
/// 3. [DiscoverFeatured] —— 图文混排：一张通栏大卡 + 若干「小图 + 多行文字」。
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
    required this.footerLabel,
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

  /// 舞台末尾那条分隔线的文字，用来和下面的完整剧库区分开。
  final String footerLabel;

  @override
  Widget build(BuildContext context) {
    final scheme = Theme.of(context).colorScheme;
    return Column(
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
        Padding(
          padding: const EdgeInsets.fromLTRB(16, 24, 16, 6),
          child: Row(
            children: [
              Text(
                footerLabel,
                style: TextStyle(
                  fontSize: 17,
                  height: 1.1,
                  fontWeight: FontWeight.w800,
                  letterSpacing: -.3,
                  color: scheme.onSurface,
                ),
              ),
              const SizedBox(width: 10),
              Expanded(
                child: Container(
                  height: 1,
                  color: scheme.outlineVariant.withValues(alpha: .6),
                ),
              ),
            ],
          ),
        ),
      ],
    );
  }
}

/// 热榜轮播：一张大卡装一部剧，6 秒自动翻页，也可以手滑。
///
/// 卡面在窄屏是"整图铺满 + 底部压黑托字"，宽屏（桌面）是"左边文字 + 右边
/// 2:3 海报"，两种都用同一套数据，不再像以前那样桌面/手机两套横幅。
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
  });

  final List<Drama> items;

  /// 角标前缀，见 [DiscoverStage.billboardLabel]。
  final String label;

  /// 角标编号起点（1 基）。
  final int startRank;
  final AppRepository repository;
  final ValueChanged<Drama> onOpen;
  final ValueChanged<Drama> onPlay;

  /// 卡片右下角的「换一批」。
  final VoidCallback onRefresh;

  /// 自动翻页间隔：够看清简介，又不至于让人等。
  static const interval = Duration(seconds: 6);

  @override
  State<DiscoverBillboard> createState() => _DiscoverBillboardState();
}

class _DiscoverBillboardState extends State<DiscoverBillboard> {
  final _pages = PageController();
  Timer? _timer;
  int _index = 0;

  /// 「换一批」图标的旋转圈数（`AnimatedRotation.turns`）。
  double _spin = 0;

  @override
  void initState() {
    super.initState();
    _arm();
  }

  @override
  void didUpdateWidget(covariant DiscoverBillboard oldWidget) {
    super.didUpdateWidget(oldWidget);
    final sameItems =
        oldWidget.items.length == widget.items.length &&
        (widget.items.isEmpty ||
            oldWidget.items.first.id == widget.items.first.id);
    if (sameItems) return;
    _index = 0;
    if (_pages.hasClients) _pages.jumpToPage(0);
    _arm();
  }

  /// 重新计时。用户手滑之后也要调一次，否则刚滑到第 3 页就立刻被自动翻走。
  void _arm() {
    _timer?.cancel();
    if (widget.items.length < 2) return;
    _timer = Timer.periodic(DiscoverBillboard.interval, (_) {
      if (!mounted || !_pages.hasClients) return;
      _pages.animateToPage(
        (_index + 1) % widget.items.length,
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
  Widget _refreshButton(BuildContext context) {
    return Tooltip(
      message: '换一批',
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
    );
  }

  @override
  Widget build(BuildContext context) {
    return LayoutBuilder(
      builder: (context, constraints) {
        final width = constraints.maxWidth;
        final wide = width >= 720;
        // 窄屏最低 268：再矮一点标题占两行时就会挤到简介。
        final height = wide ? 276.0 : (width * .78).clamp(268.0, 344.0);
        return SizedBox(
          height: height,
          child: Stack(
            children: [
              PageView.builder(
                controller: _pages,
                itemCount: widget.items.length,
                onPageChanged: (index) {
                  setState(() => _index = index);
                  _arm();
                },
                itemBuilder: (context, index) =>
                    _slide(context, widget.items[index], index, wide),
              ),
              Positioned(
                left: wide ? 42 : 34,
                bottom: 16,
                child: _dots(context),
              ),
              // 「换一批」放在卡片右下角：顶栏在 360/390 的手机上已经挤不下
              // 第四个图标（加进去直接溢出），而这里左右两侧都是空的。
              Positioned(right: 30, bottom: 14, child: _refreshButton(context)),
            ],
          ),
        );
      },
    );
  }

  Widget _dots(BuildContext context) {    if (widget.items.length < 2) return const SizedBox.shrink();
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

  Widget _slide(BuildContext context, Drama drama, int index, bool wide) {
    final radius = BorderRadius.circular(22);
    return Padding(
      padding: const EdgeInsets.symmetric(horizontal: 16),
      child: Material(
        color: Colors.transparent,
        borderRadius: radius,
        clipBehavior: Clip.antiAlias,
        child: InkWell(
          key: ValueKey('billboard-${drama.id}'),
          onTap: () => widget.onOpen(drama),
          child: Stack(
            fit: StackFit.expand,
            children: [
              _StageBackdrop(
                drama: drama,
                repository: widget.repository,
                dim: .08,
              ),
              // 上浅下深压到近黑：不管封面多亮，白字都读得出来。上半张尽量
              // 留出画面，压暗集中在下半段文字区。
              const DecoratedBox(
                decoration: BoxDecoration(
                  gradient: LinearGradient(
                    begin: Alignment.topCenter,
                    end: Alignment.bottomCenter,
                    colors: [
                      Color(0x1A0A0B10),
                      Color(0xA60A0B10),
                      Color(0xEC0A0B10),
                    ],
                    stops: [0, .42, 1],
                  ),
                ),
              ),
              if (wide)
                _wideSlide(context, drama, index)
              else
                _narrowSlide(context, drama, index),
            ],
          ),
        ),
      ),
    );
  }

  /// 窄屏：文字压在图上，底部留 40 给指示点。
  Widget _narrowSlide(BuildContext context, Drama drama, int index) {
    return Positioned(
      left: 18,
      right: 18,
      bottom: 40,
      child: Column(
        mainAxisSize: MainAxisSize.min,
        crossAxisAlignment: CrossAxisAlignment.start,
        children: [
          _rankPill(context, index),
          const SizedBox(height: 10),
          Text(
            drama.title,
            maxLines: 2,
            overflow: TextOverflow.ellipsis,
            style: const TextStyle(
              color: Colors.white,
              fontSize: 21,
              height: 1.18,
              fontWeight: FontWeight.w800,
              letterSpacing: -.4,
            ),
          ),
          const SizedBox(height: 7),
          _metaLine(context, drama, 11.5, .68),
          if (_intro(drama).isNotEmpty) ...[
            const SizedBox(height: 7),
            Text(
              _intro(drama),
              maxLines: 2,
              overflow: TextOverflow.ellipsis,
              style: TextStyle(
                color: Colors.white.withValues(alpha: .58),
                fontSize: 12,
                height: 1.5,
              ),
            ),
          ],
          const SizedBox(height: 13),
          _playButton(drama),
        ],
      ),
    );
  }

  /// 宽屏：左文右图。海报按 2:3 立在右边，比整图铺满更像"作品页"。
  Widget _wideSlide(BuildContext context, Drama drama, int index) {
    return Stack(
      fit: StackFit.expand,
      children: [
        Positioned(
          right: 26,
          top: 20,
          bottom: 20,
          child: AspectRatio(
            aspectRatio: 2 / 3,
            child: DecoratedBox(
              decoration: BoxDecoration(
                borderRadius: BorderRadius.circular(14),
                boxShadow: [
                  BoxShadow(
                    color: Colors.black.withValues(alpha: .45),
                    blurRadius: 26,
                    offset: const Offset(0, 10),
                  ),
                ],
              ),
              // 刻意不用 `DramaCover`：它会画「共 N 集」角标，而集数已经在左边
              // 的元信息里了；更重要的是整块舞台一张 `DramaCover` 都不出现，
              // 集成测试里「前 N 张海报同一行」的网格断言才不会被舞台打乱。
              child: ClipRRect(
                borderRadius: BorderRadius.circular(14),
                child: _StageBackdrop(
                  drama: drama,
                  repository: widget.repository,
                ),
              ),
            ),
          ),
        ),
        Positioned(
          left: 26,
          top: 20,
          bottom: 20,
          right: 212,
          child: Column(
            mainAxisAlignment: MainAxisAlignment.center,
            crossAxisAlignment: CrossAxisAlignment.start,
            children: [
              _rankPill(context, index),
              const SizedBox(height: 12),
              Text(
                drama.title,
                maxLines: 2,
                overflow: TextOverflow.ellipsis,
                style: const TextStyle(
                  color: Colors.white,
                  fontSize: 26,
                  height: 1.16,
                  fontWeight: FontWeight.w800,
                  letterSpacing: -.6,
                ),
              ),
              const SizedBox(height: 8),
              _metaLine(context, drama, 12, .66),
              if (_intro(drama).isNotEmpty) ...[
                const SizedBox(height: 8),
                Text(
                  _intro(drama),
                  maxLines: 2,
                  overflow: TextOverflow.ellipsis,
                  style: TextStyle(
                    color: Colors.white.withValues(alpha: .56),
                    fontSize: 12.5,
                    height: 1.5,
                  ),
                ),
              ],
              const SizedBox(height: 14),
              _playButton(drama),
            ],
          ),
        ),
      ],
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
    double alpha,
  ) {
    final text = _meta(drama);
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
        padding: const EdgeInsets.fromLTRB(14, 0, 18, 0),
        minimumSize: const Size(0, 36),
        tapTargetSize: MaterialTapTargetSize.shrinkWrap,
        shape: RoundedRectangleBorder(borderRadius: BorderRadius.circular(11)),
      ),
      child: const Row(
        mainAxisSize: MainAxisSize.min,
        children: [
          Icon(Icons.play_arrow_rounded, size: 19),
          SizedBox(width: 3),
          Text(
            '立即播放',
            style: TextStyle(fontSize: 12.5, fontWeight: FontWeight.w700),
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
            final tile =
                (constraints.maxWidth -
                    32 -
                    _gap * (columns - 1)) /
                columns;
            return Padding(
              padding: const EdgeInsets.symmetric(horizontal: 16),
              child: Wrap(
                spacing: _gap,
                runSpacing: _gap,
                children: [
                  for (final entry in categories)
                    SizedBox(
                      width: tile,
                      height: _tileHeight,
                      child: _tile(context, entry),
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
                          '${entry.count} 部',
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

/// 图文混排：第一张通栏大卡（图在上、文字在下），后面几张是「小图 + 多行
/// 文字」的信息行，行间一条很淡的分隔线。
///
/// 和轮播的区别是刻意的：轮播是"压在图上的标题"，这里是"图旁边的一段话"，
/// 一整页才不会全是同一种卡片。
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
          Padding(
            padding: const EdgeInsets.fromLTRB(88, 0, 16, 0),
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

  Widget _lead(BuildContext context, Drama drama) {
    final scheme = Theme.of(context).colorScheme;
    final radius = BorderRadius.circular(16);
    // 桌面这一张是整宽的通栏卡：148 的高度铺到 1000px 宽就成了 6.7:1 的窄条，
    // 画面全被压扁，宽屏单独加高到 200。
    final wide = MediaQuery.sizeOf(context).width >= 720;
    return Material(
      color: scheme.surfaceContainerHigh,
      borderRadius: radius,
      clipBehavior: Clip.antiAlias,
      child: InkWell(
        key: ValueKey('featured-lead-${drama.id}'),
        onTap: () => onOpen(drama),
        child: Column(
          crossAxisAlignment: CrossAxisAlignment.start,
          children: [
            SizedBox(
              height: wide ? 200 : 148,
              child: Stack(
                fit: StackFit.expand,
                children: [
                  _StageBackdrop(drama: drama, repository: repository),
                  const DecoratedBox(
                    decoration: BoxDecoration(
                      gradient: LinearGradient(
                        begin: Alignment.topCenter,
                        end: Alignment.bottomCenter,
                        colors: [Color(0x00000000), Color(0xE6000000)],
                        stops: [.3, 1],
                      ),
                    ),
                  ),
                  Positioned(
                    left: 14,
                    right: 14,
                    bottom: 11,
                    child: Column(
                      mainAxisSize: MainAxisSize.min,
                      crossAxisAlignment: CrossAxisAlignment.start,
                      children: [
                        Text(
                          drama.title,
                          maxLines: 1,
                          overflow: TextOverflow.ellipsis,
                          style: const TextStyle(
                            color: Colors.white,
                            fontSize: 17,
                            height: 1.15,
                            fontWeight: FontWeight.w800,
                            letterSpacing: -.3,
                          ),
                        ),
                        const SizedBox(height: 4),
                        Text(
                          _meta(drama),
                          maxLines: 1,
                          overflow: TextOverflow.ellipsis,
                          style: TextStyle(
                            color: Colors.white.withValues(alpha: .72),
                            fontSize: 11,
                          ),
                        ),
                      ],
                    ),
                  ),
                ],
              ),
            ),
            Padding(
              padding: const EdgeInsets.fromLTRB(14, 12, 14, 14),
              child: Text(
                _intro(drama).isEmpty ? '点开看看这部剧。' : _intro(drama),
                maxLines: 2,
                overflow: TextOverflow.ellipsis,
                style: TextStyle(
                  fontSize: 12.5,
                  height: 1.5,
                  color: scheme.onSurfaceVariant,
                ),
              ),
            ),
          ],
        ),
      ),
    );
  }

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
              width: 72,
              height: 100,
              child: ClipRRect(
                borderRadius: BorderRadius.circular(11),
                // 同上：舞台里不用 `DramaCover`，集数交给右边的元信息行。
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
                    height: 100,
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
                        const SizedBox(height: 5),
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
