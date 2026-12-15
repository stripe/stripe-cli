'use strict';
const fs = require('node:fs');
const path = require('node:path');

const fromCheckout = path.basename(path.resolve(__dirname, '../..')) === 'npm';
for (const filename of ['install.sh', 'install.ps1']) {
  const bundled = path.join(__dirname, filename);
  if (fromCheckout) {
    fs.copyFileSync(path.resolve(__dirname, '../../../scripts', filename), bundled);
  } else {
    fs.accessSync(bundled);
  }
}
