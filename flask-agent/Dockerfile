# SkillMatch Flask agent (web UI + LLM orchestrator).
FROM python:3.12-slim

WORKDIR /app

# Install deps first so the layer is cached unless requirements change.
COPY requirements.txt ./
RUN pip install --no-cache-dir -r requirements.txt

COPY . .

# SQLite chat history lives here; mounted as a volume in docker-compose.
RUN mkdir -p /app/data
ENV CHAT_DB_PATH=/app/data/chat.db

EXPOSE 5000

# FLASK_HOST is set to 0.0.0.0 by docker-compose so the app is reachable from the
# host; the bare-metal default stays 127.0.0.1 (see app.py).
CMD ["python", "app.py"]
