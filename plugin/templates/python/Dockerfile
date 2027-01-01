FROM python:3.15-slim
WORKDIR /app
# Dependencies first, so that they fail or succeed before the app does.
COPY requirements.txt ./
RUN pip install --no-cache-dir -r requirements.txt
COPY . .
USER 1000
# Without -u, print() reaches the log late.
CMD ["python", "-u", "app.py"]
