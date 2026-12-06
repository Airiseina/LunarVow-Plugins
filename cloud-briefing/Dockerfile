FROM python:3.12-slim
WORKDIR /app
ENV PYTHONDONTWRITEBYTECODE=1 PYTHONUNBUFFERED=1 TZ=Asia/Shanghai
COPY requirements.txt ./
RUN pip install --no-cache-dir -r requirements.txt && useradd --uid 10001 --create-home plugin && mkdir -p /app/data && chown plugin:plugin /app/data
COPY cloud_briefing ./cloud_briefing
USER plugin
EXPOSE 8090
CMD ["python", "-m", "cloud_briefing"]
