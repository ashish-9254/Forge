# Built from the repository root, so that the shared contracts are in reach.
FROM python:3.12-slim
WORKDIR /app/services/ai_mcp
COPY services/ai_mcp/requirements.txt ./
RUN pip install --no-cache-dir -r requirements.txt
COPY contracts /app/contracts
COPY services/ai_mcp ./
RUN sh gen.sh && useradd --system --uid 10001 --no-create-home forge
USER forge
EXPOSE 8082
CMD ["python", "main.py"]
