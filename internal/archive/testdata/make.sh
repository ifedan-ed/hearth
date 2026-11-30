#!/bin/sh
# Makes the archive fixtures with the real tools (7-Zip, Info-ZIP, RAR 7.11,
# GNU tar with gzip, bzip2 and xz), in a throwaway Debian trixie container:
#   docker run --rm -v $PWD/make.sh:/make.sh:ro -v $PWD:/out debian:trixie /make.sh
# The password is Secret123; the contents are made up.
set -e
sed -i 's/Components: main/Components: main non-free/' /etc/apt/sources.list.d/debian.sources
apt-get update -qq >/dev/null
DEBIAN_FRONTEND=noninteractive apt-get install -y -qq 7zip zip rar xz-utils bzip2 >/dev/null
cd /tmp && mkdir -p src/Folder && cd src
printf 'Hello from a made-up archive.\n' > hello.txt
printf 'Notes inside a folder.\nSecond line.\n' > Folder/notes.txt
# 7-Zip's zip encryptions and a plain zip; Info-ZIP's ZipCrypto.
7z a -tzip -pSecret123 -mem=AES256 /out/7zip-aes256.zip hello.txt Folder >/dev/null
7z a -tzip -pSecret123 -mem=AES128 -mx0 /out/7zip-aes128-store.zip hello.txt Folder >/dev/null
7z a -tzip -pSecret123 -mem=ZipCrypto /out/7zip-zipcrypto.zip hello.txt Folder >/dev/null
7z a -tzip /out/7zip-plain.zip hello.txt Folder >/dev/null
zip -q -r -P Secret123 /out/infozip-zipcrypto.zip hello.txt Folder
tar cJf /out/made.tar.xz hello.txt Folder
tar cjf /out/made.tar.bz2 hello.txt Folder
tar czf /out/made.tar.gz hello.txt Folder
rar a -inul /out/rar5-plain.rar hello.txt Folder
rar a -inul -pSecret123 /out/rar5-pass.rar hello.txt Folder
rar a -inul -hpSecret123 /out/rar5-headers.rar hello.txt Folder
ls -la /out
