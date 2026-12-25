'use strict';

const login = document.querySelector('#login');
const tabs = document.querySelector('#tabs');
const products = document.querySelector('#products');
const orders = document.querySelector('#orders');
const search = document.querySelector('#search');
const period = document.querySelector('#period');
const results = document.querySelector('#results');
const header = document.querySelector('.list-header');
const rows = document.querySelector('#rows');
const message = document.querySelector('#status');
const pages = document.querySelector('#pages');
const prev = document.querySelector('#prev');
const next = document.querySelector('#next');
const current = document.querySelector('#current');
let token = '';
let view = 'products';
let page = 1;
let filters = new URLSearchParams(new FormData(search));
let pending;

function cell(value, className = '') {
  const column = document.createElement('span');
  column.className = className;
  column.textContent = value || '—';
  return column;
}

function money(value) {
  if (value === '' || !Number.isFinite(Number(value))) return '—';
  return '¥' + Number(value).toFixed(2);
}

function renderProduct(item) {
  const row = document.createElement('article');
  const detail = cell(item.title, 'name');
  detail.append(cell([item.platform, item.shop].filter(Boolean).join(' · '), 'meta'));
  row.append(detail, cell(money(item.price), 'price'), cell(money(item.commission), 'fee'),
    cell(item.commissionRate ? item.commissionRate + '%' : '—', 'rate'));
  return row;
}

const orderStatuses = { 0: '未付款', 1: '已付款', 2: '待结算', 3: '已结算', 4: '无效订单' };

function renderOrder(item) {
  const row = document.createElement('article');
  const detail = cell(item.title || item.platform || '平台订单', 'name');
  detail.append(cell([item.platform, item.created].filter(Boolean).join(' · '), 'meta'));
  const status = orderStatuses[item.status] || '待核对';
  const fee = ['1', '2', '3'].includes(item.status) ? money(item.fee) : '—';
  const payment = { 0: '未入账', 1: '已入账' }[item.creditStatus] || '—';
  row.append(detail, cell(status, 'price'), cell(fee, 'fee'), cell(payment, 'rate'));
  return row;
}

function render(data) {
  const catalog = view === 'products';
  const columns = catalog ? ['商品 / 店铺', '商品价格', '预估佣金', '佣金比例'] : ['订单 / 下单时间', '订单状态', '订单佣金', '入账状态'];
  const periodText = catalog
    ? '商品更新于 ' + new Date(data.fetched).toLocaleTimeString('zh-CN', { timeZone: 'Asia/Shanghai', hour12: false }) + '（北京时间）'
    : data.start + ' 至 ' + data.end;
  const empty = catalog ? '没有匹配的单品' : '该时段暂无回传订单';
  message.textContent = periodText + ' · ' + (data.items.length ? '本页 ' + data.items.length + ' 条' : empty);
  header.replaceChildren(...columns.map(label => cell(label)));
  rows.replaceChildren(...data.items.map(catalog ? renderProduct : renderOrder));
  results.hidden = !data.items.length;
  pages.hidden = page === 1 && !data.more;
  prev.disabled = page === 1;
  next.disabled = !data.more;
  current.textContent = '第 ' + page + ' 页';
}

async function load(targetPage = 1) {
  pending?.abort();
  const request = new AbortController();
  pending = request;
  results.hidden = pages.hidden = true;
  rows.replaceChildren();
  message.textContent = '正在查询…';
  const params = new URLSearchParams(filters);
  params.set('page', targetPage);
  try {
    const response = await fetch('/api/admin/' + view + '?' + params, {
      cache: 'no-store',
      headers: token ? { 'X-Admin-Token': token } : {},
      signal: request.signal,
    });
    const data = await response.json();
    if (request.signal.aborted) return;
    if (response.status === 401) {
      login.hidden = false;
      tabs.hidden = products.hidden = orders.hidden = true;
      message.textContent = token ? data.error : '';
      token = '';
      document.querySelector('#token').focus();
      return;
    }
    if (response.status !== 403) {
      login.hidden = true;
      tabs.hidden = false;
      products.hidden = view !== 'products';
      orders.hidden = view !== 'orders';
    }
    if (!response.ok) throw new Error(data.error || '查询失败');
    page = targetPage;
    if (view === 'orders') filters.set('end', data.end);
    render(data);
  } catch (error) {
    if (!request.signal.aborted) message.textContent = error.message || '查询失败，请稍后重试';
  }
}

function query() {
  filters = new URLSearchParams(new FormData(view === 'products' ? search : period));
  if (view === 'orders') {
    const end = filters.get('end').replace('T', ' ');
    if (end) filters.set('end', end.length === 16 ? end + ':00' : end);
  }
  load();
}

tabs.addEventListener('click', event => {
  const button = event.target.closest('[data-view]');
  if (!button || view === button.dataset.view) return;
  view = button.dataset.view;
  for (const tab of tabs.querySelectorAll('button')) tab.setAttribute('aria-pressed', String(tab === button));
  products.hidden = view !== 'products';
  orders.hidden = view !== 'orders';
  query();
});
login.addEventListener('submit', event => {
  event.preventDefault();
  token = document.querySelector('#token').value.trim();
  login.reset();
  load();
});
for (const form of [search, period]) {
  form.addEventListener('submit', event => {
    event.preventDefault();
    query();
  });
}
search.elements.source.addEventListener('change', query);
period.addEventListener('reset', () => {
  filters = new URLSearchParams();
  load();
});
prev.addEventListener('click', () => load(page - 1));
next.addEventListener('click', () => load(page + 1));
load();
