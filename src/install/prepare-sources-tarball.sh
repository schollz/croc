#!/bin/bash
tmp=$(mktemp -d)
echo $VERSION
git clone -b v${VERSION} --depth 1 https://github.com/homura-ai/akesi $tmp/akesi-${VERSION}
(cd $tmp/akesi-${VERSION} && go mod tidy && go mod vendor)
(cd $tmp && tar -cvzf akesi_${VERSION}_src.tar.gz akesi-${VERSION})
mv $tmp/akesi_${VERSION}_src.tar.gz dist/
