# Browser test of the web interface (scripts/web-e2e.sh): the official Playwright image,
# pinned, carries the browsers; the Python package of the same version is added here.
FROM mcr.microsoft.com/playwright/python:v1.55.0-noble
RUN pip install --no-cache-dir --break-system-packages playwright==1.55.0
