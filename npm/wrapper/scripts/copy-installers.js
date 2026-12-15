'use strict';
const fs = require('node:fs');
const path = require('node:path');

const checkout = path.basename(path.resolve(__dirname, '../..')) === 'npm';
for (const filename of ['install.sh', 'install.ps1']) {
  const bundled = path.join(__dirname, filename);
  if (checkout) fs.copyFileSync(path.resolve(__dirname, '../../../scripts', filename), bundled);
  else fs.accessSync(bundled);
}
