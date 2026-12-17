'use strict';

const root = document.getElementById('root');
const input = document.createElement('textarea');
const label = document.createElement('label');
label.textContent = '输入要统计的文本';
input.maxLength = 32000;
input.rows = 8;
input.spellcheck = false;
label.append(input);
const button = document.createElement('button');
button.textContent = '统计';
const result = document.createElement('output');
root.append(label, button, result);
button.onclick = async () => {
  button.disabled = true;
  try {
    const { lines, characters, bytes } = await window.aih.call('count', { text: input.value });
    result.textContent = `${lines} 行 · ${characters} 个 Unicode 码点 · ${bytes} 字节 (UTF-8)`;
  } catch (error) {
    result.textContent = error.message;
  } finally {
    button.disabled = false;
  }
};
