# Fills an empty ArchiveBox with made-up pages for real_test.go, through its
# own models (archivebox manage shell). Every page is private, as a real
# archive's are.
import random
from datetime import timedelta
from pathlib import Path

from django.contrib.auth import get_user_model
from django.utils import timezone

from archivebox.api.models import APIToken
from archivebox.core.models import ArchiveResult, Snapshot, SnapshotTag, Tag
from archivebox.crawls.models import Crawl

now = timezone.now()
owner = get_user_model().objects.create_superuser("test", "test@example.org", "made-up")
APIToken.objects.create(created_by=owner, token="a" * 32)
APIToken.objects.create(created_by=owner, token="b" * 32, expires=now + timedelta(days=5))
APIToken.objects.create(created_by=owner, token="c" * 32, expires=now - timedelta(days=5))
crawl = Crawl.objects.create(urls="https://example.org/", created_by=owner, status="sealed", retry_at=None, config={"PERMISSIONS": "private"})
# The last 300 were saved in one instant, as pages brought in together are.
saved = {i: now - timedelta(minutes=min(i, 150)) for i in range(450)}
order = list(range(450))
random.Random(3).shuffle(order)
Snapshot.objects.bulk_create([
    Snapshot(url=f"https://example.org/{i}", title=f"Page {i}", timestamp=str((now - timedelta(minutes=i)).timestamp()), bookmarked_at=saved[i],
             created_at=saved[i], crawl=crawl, status="sealed", retry_at=None, config={"PERMISSIONS": "private"})
    for i in order
])
page = Snapshot.objects.get(url="https://example.org/0")
tag = Tag(name="long reads")
tag.save()
SnapshotTag.objects.create(snapshot=page, tag=tag)
kinds = {"html": "text/html", "txt": "text/plain", "mp4": "video/mp4", "mkv": "", "png": "image/png", "pdf": "application/pdf"}
for plugin, files in {
    "readability": {"content.html": b"<p>clean</p>", "content.txt": b"clean"},
    "htmltotext": {"htmltotext.txt": b"every word"},
    "singlefile": {"singlefile.html": b"<html><p>saved</p></html>"},
    "ytdlp": {"A video [1] é.mp4": b"0123456789", "Another.mkv": b"0123"},
    "screenshot": {"screenshot.png": b"png"},
    "pdf": {"output.pdf": b"%PDF-1.4"},
}.items():
    listed = {}
    for name, data in files.items():
        at = Path(page.output_dir) / plugin / name
        at.parent.mkdir(parents=True, exist_ok=True)
        at.write_bytes(data)
        end = name.rsplit(".", 1)[1]
        listed[name] = {"extension": end, "mimetype": kinds[end], "size": len(data)}
    ArchiveResult.objects.create(snapshot=page, plugin=plugin, hook_name=f"on_Snapshot__50_{plugin}", status="succeeded", output_files=listed, output_str="x")
print("SEEDED")
