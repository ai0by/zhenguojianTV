import 'package:duanju_app/catalog_sort.dart';
import 'package:duanju_app/catalog_sort_sheet.dart';
import 'package:flutter/material.dart';
import 'package:flutter_test/flutter_test.dart';

void main() {
  group('buildFilterDimensions 按站源生成', () {
    test('维度顺序分类→时间→年份→状态→标签→排序，没数据不生成', () {
      final dimensions = buildFilterDimensions(
        state: const FilterState(
          category: 'category:国产',
          time: 'category:近24小时',
          year: '2025',
          release: 'finished',
          sort: CatalogSort.views,
        ),
        capabilities: catalogCapabilitiesFor(['modu']),
        categoryOptions: const [
          FilterOption('category:国产', '国产'),
          FilterOption('category:日韩', '日韩'),
        ],
        timeOptions: const [FilterOption('category:近24小时', '近24小时')],
        yearOptions: const [FilterOption('2025', '2025')],
        releaseEnabled: true,
        releaseMode: '站源',
        sorts: const [CatalogSort.source, CatalogSort.views],
        remoteSorts: const {},
      );
      expect(dimensions.map((dimension) => dimension.id), [
        FilterDimensionId.category,
        FilterDimensionId.time,
        FilterDimensionId.year,
        FilterDimensionId.release,
        FilterDimensionId.sort,
      ]);
      expect(dimensions.first.modeLabel, '站源');
    });

    test('无分类源与单分类源不生成分类组，单集源无状态组', () {
      final huangdou = buildFilterDimensions(
        state: const FilterState(),
        capabilities: catalogCapabilitiesFor(['huangdou']),
        sorts: const [CatalogSort.source, CatalogSort.heat],
      );
      expect(
        huangdou.map((dimension) => dimension.id),
        isNot(contains(FilterDimensionId.category)),
      );
      final r18 = buildFilterDimensions(
        state: const FilterState(),
        capabilities: catalogCapabilitiesFor(['modu-r18']),
        categoryOptions: const [FilterOption('category:里番', '里番')],
        timeOptions: const [FilterOption('category:近7天', '近7天')],
        releaseEnabled: true,
      );
      expect(
        r18.map((dimension) => dimension.id),
        isNot(contains(FilterDimensionId.category)),
      );
      final senlin = buildFilterDimensions(
        state: const FilterState(),
        capabilities: catalogCapabilitiesFor(['senlin']),
        categoryOptions: const [
          FilterOption('category:甲', '甲'),
          FilterOption('category:乙', '乙'),
        ],
        releaseEnabled: false,
      );
      expect(
        senlin.map((dimension) => dimension.id),
        isNot(contains(FilterDimensionId.release)),
      );
    });

    test('多选交集：时间组全源支持才声明，标签单源', () {
      expect(catalogCapabilitiesFor(['senlin', 'modu']).time, isTrue);
      expect(catalogCapabilitiesFor(['senlin', 'hongguo']).time, isFalse);
      expect(catalogCapabilitiesFor(['giri']).season, isTrue);
      expect(catalogCapabilitiesFor(['giri', 'modu']).season, isFalse);
      expect(catalogCapabilitiesFor(['huangdou']).category, isFalse);
    });

    test('FilterState 活跃计数与逐维清除', () {
      const state = FilterState(
        category: 'category:国产',
        time: 'category:近24小时',
        year: '2025',
        tags: {'甜宠', '逆袭'},
        sort: CatalogSort.views,
      );
      expect(state.activeCount, 5);
      expect(state.activeFilterCount, 4);
      expect(state.clearDimension(FilterDimensionId.time).time, isEmpty);
      expect(
        state.clearDimension(FilterDimensionId.tags, '甜宠').tags,
        {'逆袭'},
      );
      expect(state.cleared().activeCount, 0);
    });
  });

  Widget panel({
    required List<FilterDimension> dimensions,
    required void Function(FilterDimensionId, String) onDimension,
    required VoidCallback onClearAll,
  }) => MaterialApp(
    home: Scaffold(
      body: CatalogViewPanel(
        view: const CatalogView(),
        dimensions: dimensions,
        onDimensionChanged: onDimension,
        onClearAll: onClearAll,
        onChanged: (_) {},
        onClose: () {},
        loadedCount: 20,
      ),
    ),
  );

  testWidgets('面板分类点选、已选汇总清除、一键全清', (tester) async {
    final picks = <String>[];
    var cleared = false;
    final dimensions = buildFilterDimensions(
      state: const FilterState(
        category: 'category:国产',
        time: 'category:近24小时',
      ),
      capabilities: catalogCapabilitiesFor(['modu']),
      categoryOptions: const [
        FilterOption('category:国产', '国产'),
        FilterOption('category:日韩', '日韩'),
      ],
      timeOptions: const [FilterOption('category:近24小时', '近24小时')],
      sorts: const [CatalogSort.source],
    );
    await tester.pumpWidget(
      panel(
        dimensions: dimensions,
        onDimension: (id, value) => picks.add('${id.name}=$value'),
        onClearAll: () => cleared = true,
      ),
    );
    expect(find.byKey(const ValueKey('catalog-dimension-category')), findsOneWidget);
    expect(
      find.byKey(const ValueKey('filter-summary-category-category:国产')),
      findsOneWidget,
    );
    await tester.tap(
      find.byKey(const ValueKey('catalog-category-option-category:日韩')),
    );
    expect(picks, ['category=category:日韩']);
    await tester.tap(
      find.byKey(const ValueKey('filter-summary-time-category:近24小时')),
    );
    expect(picks.last, 'time=');
    await tester.tap(find.byKey(const ValueKey('catalog-view-reset')));
    expect(cleared, isTrue);
    expect(find.text('一键清除'), findsOneWidget);
  });

  testWidgets('大分类组内搜索与展开全部，已选置顶', (tester) async {
    final dimensions = buildFilterDimensions(
      state: const FilterState(category: 'category:类29'),
      capabilities: catalogCapabilitiesFor(['huangju']),
      categoryOptions: [
        for (var index = 0; index < 30; index++)
          FilterOption('category:类$index', '类$index'),
      ],
      sorts: const [CatalogSort.source],
    );
    await tester.pumpWidget(
      panel(dimensions: dimensions, onDimension: (_, _) {}, onClearAll: () {}),
    );
    // 已选置顶可见，未展开时靠后的选项不铺开。
    expect(
      find.byKey(const ValueKey('catalog-category-option-category:类29')),
      findsOneWidget,
    );
    expect(
      find.byKey(const ValueKey('catalog-category-option-category:类20')),
      findsNothing,
    );
    expect(
      find.byKey(const ValueKey('catalog-dimension-search-category')),
      findsOneWidget,
    );
    await tester.enterText(
      find.byKey(const ValueKey('catalog-dimension-search-category')),
      '类2',
    );
    await tester.pump();
    expect(
      find.byKey(const ValueKey('catalog-category-option-category:类20')),
      findsOneWidget,
    );
    await tester.enterText(
      find.byKey(const ValueKey('catalog-dimension-search-category')),
      '',
    );
    await tester.pump();
    await tester.tap(
      find.byKey(const ValueKey('catalog-dimension-expand-category')),
    );
    await tester.pump();
    expect(
      find.byKey(const ValueKey('catalog-category-option-category:类20')),
      findsOneWidget,
    );
  });
}
