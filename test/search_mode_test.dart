import 'package:duanju_app/catalog_browser.dart';
import 'package:duanju_app/local_store.dart';
import 'package:duanju_app/models.dart';
import 'package:duanju_app/search_input.dart';
import 'package:flutter/material.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:shared_preferences/shared_preferences.dart';

import 'fixtures.dart';

class _ModeRepository extends FixtureRepository {
  final searches = <String>[];
  @override
  Future<CatalogPage> search(
    String source, {
    required String query,
    int page = 1,
    String category = '',
    String sort = '',
    String searchMode = '',
    bool force = false,
    bool television = false,
  }) async {
    searches.add('$source|$query|$page|$searchMode');
    return CatalogPage(const [
      Drama(id: 'senlin:1', source: 'senlin', title: '搜索结果'),
    ], page: page);
  }
}

void main() {
  test('catalog browser forwards searchMode to repository.search', () async {
    final repository = _ModeRepository();
    final browser = CatalogBrowser(repository);
    const group = SourceGroup('senlin', '森林资源', [SourceSite.senlin]);
    await browser.load(group, query: '秘事', searchMode: 'local');
    await browser.load(group, query: '秘事', searchMode: 'remote');
    expect(repository.searches, [
      'senlin|秘事|1|local',
      'senlin|秘事|1|remote',
    ]);
  });

  testWidgets('search mode selector switches between remote and local', (
    tester,
  ) async {
    var mode = 'remote';
    await tester.pumpWidget(
      MaterialApp(
        home: Scaffold(
          body: StatefulBuilder(
            builder: (context, setState) => SearchModeSelector(
              mode: mode,
              onChanged: (value) => setState(() => mode = value),
            ),
          ),
        ),
      ),
    );
    expect(find.text('远程搜索'), findsOneWidget);
    expect(find.text('本地缓存'), findsOneWidget);
    await tester.tap(find.byKey(const ValueKey('search-mode-local')));
    await tester.pumpAndSettle();
    expect(mode, 'local');
    await tester.tap(find.byKey(const ValueKey('search-mode-remote')));
    await tester.pumpAndSettle();
    expect(mode, 'remote');
    expect(tester.takeException(), isNull);
  });

  test('search mode persists in local store and defaults to remote', () async {
    SharedPreferences.setMockInitialValues(const {});
    final store = LocalStore(await SharedPreferences.getInstance());
    addTearDown(store.dispose);
    expect(store.searchMode, 'remote');
    await store.setSearchMode('local');
    expect(store.searchMode, 'local');
    await store.setSearchMode('remote');
    expect(store.searchMode, 'remote');
  });
}
