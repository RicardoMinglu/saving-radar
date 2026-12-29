const productGrid = document.querySelector('#product-grid');
const productStatus = document.querySelector('#product-status');
const productTabs = document.querySelector('.product-tabs');
const productMore = document.querySelector('#product-more');
const productSources = ['jd', 'pdd', 'taobao'];
const catalog = {
  source: 'all',
  query: '',
  items: [],
  next: new Map(),
  request: null,
};

function inProductView() {
  return document.body.classList.contains('product-view');
}

function handleSearch() {
  clearTimeout(searchTimer);
  const value = els.searchInput.value;
  els.clearSearch.hidden = !value;
  if (inProductView()) {
    catalog.query = value;
    catalog.request?.abort();
    productMore.disabled = true;
    searchTimer = setTimeout(() => loadProducts(), value ? 400 : 0);
  } else {
    state.query = value;
    searchTimer = setTimeout(resetPaginationAndRender, value ? 230 : 0);
  }
}

function changeView() {
  clearTimeout(searchTimer);
  const products = location.hash !== '#activities';
  document.body.classList.toggle('product-view', products);
  for (const link of document.querySelectorAll('.view-nav a')) {
    if (link.hash === (products ? '#products' : '#activities')) link.setAttribute('aria-current', 'page');
    else link.removeAttribute('aria-current');
  }
  els.searchInput.value = products ? catalog.query : state.query;
  els.searchInput.placeholder = products ? '搜商品名称，如纸巾、咖啡、耳机' : '搜美团、外卖、打车、酒店、加油或关键词';
  els.searchInput.setAttribute('aria-label', products ? '搜索商品' : '搜索优惠活动');
  if (products) els.searchInput.maxLength = 60;
  else els.searchInput.removeAttribute('maxlength');
  els.clearSearch.hidden = !els.searchInput.value;
  window.scrollTo(0, 0);
  if (products) {
    pendingRequest?.abort();
    loadProducts();
  } else {
    catalog.request?.abort();
    loadActivities();
  }
}

function money(value) {
  return '¥' + value.toFixed(2);
}

function productImage(item) {
  const image = item.image
    ? `<img src="${escapeHTML(item.image)}" alt="" loading="lazy" decoding="async" referrerpolicy="no-referrer" onerror="this.remove()">` : '';
  return `<span class="product-photo"><span aria-hidden="true">${escapeHTML(item.platform)} · 暂无图</span>${image}</span>`;
}

function productPrices(item) {
  const reference = item.marketPrice > item.price ? `<s>${money(item.marketPrice)}</s>` : '';
  return `
    <span class="product-price" aria-label="参考到手价 ${money(item.price)}"><strong>${money(item.price)}</strong>${reference}</span>`;
}

function productCard(item, index) {
  return `
    <button type="button" class="product-card" data-product="${index}" aria-haspopup="dialog">
      ${productImage(item)}
      <span class="product-info">
        <span class="product-name"><span class="product-platform source-${item.source}">${escapeHTML(item.platform)}</span>${escapeHTML(item.title)}</span>
        <span class="product-shop">${escapeHTML(item.shop)}</span>
        ${productPrices(item)}
        <span class="product-cta">查看单品<span aria-hidden="true">→</span></span>
      </span>
    </button>`;
}

async function fetchProductPage(source, page, signal) {
  const params = new URLSearchParams({ source, page, q: catalog.query.trim() });
  const response = await fetch(`/api/products?${params}`, { cache: 'no-store', signal });
  const data = await response.json().catch(() => ({}));
  if (!response.ok || !Array.isArray(data.items)) throw new Error(data.error || '单品加载失败，请稍后重试');
  return data;
}

function displayProductStatus(message, action = '') {
  productStatus.textContent = message;
  if (action) {
    const button = document.createElement('button');
    button.type = 'button';
    button.textContent = action;
    productStatus.append(button);
  }
}

async function loadProducts(append = false) {
  clearTimeout(searchTimer);
  catalog.request?.abort();
  const request = new AbortController();
  catalog.request = request;
  const keyword = catalog.query.trim();
  const sources = catalog.source === 'all' ? productSources : [catalog.source];
  if (!append) {
    catalog.items = [];
    catalog.next = new Map(sources.map(source => [source, 1]));
    productGrid.replaceChildren();
    productMore.parentElement.hidden = true;
    document.querySelector('#product-heading').textContent = keyword ? `“${keyword}” 的搜索结果` : '精选单品';
  }
  productGrid.setAttribute('aria-busy', 'true');
  productMore.disabled = true;
  displayProductStatus(append ? '正在加载更多单品…' : '正在获取优惠单品…');
  const pages = [...catalog.next];
  const results = await Promise.allSettled(pages.map(([source, page]) => fetchProductPage(source, page, request.signal)));
  if (request.signal.aborted) return;

  const errors = new Set();
  const lists = [];
  results.forEach((result, index) => {
    const [source, page] = pages[index];
    if (result.status === 'rejected') {
      errors.add(result.reason.message);
      return;
    }
    if (result.value.more) catalog.next.set(source, page + 1);
    else catalog.next.delete(source);
    lists.push(result.value.items);
  });

  // Alternate platforms, retaining the ranking within each result list.
  const previous = catalog.items.length;
  const seen = new Set(catalog.items.map(item => item.id));
  for (let i = 0; i < Math.max(0, ...lists.map(list => list.length)); i++) {
    for (const list of lists) {
      const item = list[i];
      if (!item || seen.has(item.id)) continue;
      seen.add(item.id);
      catalog.items.push(item);
    }
  }
  productGrid.insertAdjacentHTML('beforeend', catalog.items.slice(previous).map((item, i) => productCard(item, previous + i)).join(''));
  productGrid.removeAttribute('aria-busy');
  productMore.disabled = false;
  productMore.parentElement.hidden = !catalog.next.size || !catalog.items.length;
  productMore.textContent = errors.size && !lists.length ? '重试加载' : '加载更多单品';
  if (errors.size) {
    displayProductStatus([...errors].join('，'), '重试');
  } else if (!catalog.items.length) {
    displayProductStatus(keyword ? '没有找到相关优惠单品，试试其他关键词或平台。' : '该平台暂时没有优惠单品。', '查看全部单品');
  } else {
    displayProductStatus('');
  }
}

function showProduct(item) {
  openModal(`
    <span class="modal-kicker">${escapeHTML(item.platform)} · 优惠单品</span>
    <div class="product-detail">
      ${productImage(item)}
      <div>
        <h2 id="modal-title">${escapeHTML(item.title)}</h2>
        <p>${escapeHTML(item.shop)}</p>
        ${productPrices(item)}
      </div>
    </div>
    <p class="modal-note">下单前请核对商品规格，价格和优惠以平台结算页为准。</p>
    <div class="product-link" role="status"></div>
  `);
  const panel = els.modalContent.querySelector('.product-link');
  async function convert() {
    panel.textContent = '正在获取商品链接…';
    try {
      const { link } = await requestConversion(item.id);
      if (!link) throw new Error('暂无可用的商品链接');
      panel.innerHTML = `
        <div class="modal-actions">
          <a class="btn-primary modal-link-btn" href="${escapeHTML(link)}" target="_blank" rel="sponsored noopener noreferrer">去${escapeHTML(item.platform)}购买</a>
          <button type="button" class="btn-secondary">复制商品链接</button>
        </div>`;
      panel.querySelector('button').onclick = () => copyText(link)
        .then(() => showToast('已复制商品链接'))
        .catch(() => showToast('请长按购买按钮复制链接'));
    } catch (error) {
      panel.textContent = error.message || '获取商品链接失败';
      panel.insertAdjacentHTML('beforeend', `
        <div class="modal-actions">
          <button class="btn-primary" type="button">重新获取链接</button>
          <button class="btn-secondary" type="button">复制商品名</button>
        </div>`);
      panel.querySelector('.btn-primary').onclick = convert;
      panel.querySelector('.btn-secondary').onclick = () => copyText(item.title)
        .then(() => showToast('已复制商品名'))
        .catch(() => showToast('请长按标题复制商品名'));
    }
  }
  convert();
}

function initCatalog() {
  productTabs.addEventListener('click', event => {
    const button = event.target.closest('[data-source]');
    if (!button || catalog.source === button.dataset.source) return;
    catalog.source = button.dataset.source;
    productTabs.querySelectorAll('button').forEach(tab => tab.setAttribute('aria-pressed', String(tab === button)));
    window.scrollTo(0, 0);
    loadProducts();
  });
  productGrid.addEventListener('click', event => {
    const card = event.target.closest('[data-product]');
    if (card) showProduct(catalog.items[Number(card.dataset.product)]);
  });
  productMore.addEventListener('click', () => loadProducts(true));
  productStatus.addEventListener('click', event => {
    if (!event.target.closest('button')) return;
    if (catalog.next.size) return loadProducts(Boolean(catalog.items.length));
    els.searchInput.value = '';
    catalog.query = '';
    els.clearSearch.hidden = true;
    if (catalog.source === 'all') loadProducts();
    else productTabs.querySelector('[data-source="all"]').click();
  });
  window.addEventListener('hashchange', changeView);
  changeView();
}
