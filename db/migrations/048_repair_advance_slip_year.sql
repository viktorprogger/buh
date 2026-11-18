UPDATE slip_records AS s
SET year = 2027
WHERE s.managed_entrepreneur_id IS NOT NULL
  AND s.advance = TRUE
  AND s.year = 2026
  AND regexp_count(s.purpose, '(?i)(^|[^[:alnum:]])(za|за)[[:space:]]+20[0-9]{2}\.') = 1
  AND regexp_count(s.purpose, '(?i)(^|[^[:alnum:]])(za|за)[[:space:]]+2027\.') = 1
  AND NOT EXISTS (
      SELECT 1
      FROM slip_records AS existing
      WHERE existing.managed_entrepreneur_id = s.managed_entrepreneur_id
        AND existing.advance = TRUE
        AND existing.year = 2027
  );

UPDATE slip_records AS s
SET year = 2027
WHERE s.entrepreneur_user_id IS NOT NULL
  AND s.advance = TRUE
  AND s.year = 2026
  AND regexp_count(s.purpose, '(?i)(^|[^[:alnum:]])(za|за)[[:space:]]+20[0-9]{2}\.') = 1
  AND regexp_count(s.purpose, '(?i)(^|[^[:alnum:]])(za|за)[[:space:]]+2027\.') = 1
  AND NOT EXISTS (
      SELECT 1
      FROM slip_records AS existing
      WHERE existing.entrepreneur_user_id = s.entrepreneur_user_id
        AND existing.advance = TRUE
        AND existing.year = 2027
  );

INSERT INTO app_updates (
    id, title_sr, body_sr, title_en, body_en, title_ru, body_ru, published_at
) VALUES (
    '00000000-0000-0000-0000-000000000049',
    'Исправка године аконтационих уплатница',
    '<p>Исправили смо грешку код увоза решења која садрже уплатнице за две пореске године. Привремене аконтационе уплатнице за 2027. годину могле су да буду сачуване као уплатнице за 2026. годину, па их преузимање аконтација за текућу 2027. годину није приказивало. Увоз сада чува аконтације према години из позива на број/сврхе плаћања, а историјски подаци су исправљени. Редовне уплатнице за 2026. годину нису промењене. Исто понашање важи и за предузетнике којима управља књиговођа и за самосталне предузетнике који увозе своје уплатнице.</p>',
    'Correction of advance payment slip years',
    '<p>We corrected an issue when importing decisions that contain payment slips for two tax years. Temporary advance slips for 2027 could be stored as 2026 slips, so current-year grouped advance downloads in 2027 could omit them. The importer now stores advances according to the year in the payment purpose, and historical records have been repaired. Regular 2026 slips are unchanged. The same behavior applies to accountant-managed entrepreneurs and standalone entrepreneur-user imports.</p>',
    'Исправление года авансовых платёжных документов',
    '<p>Мы исправили ошибку при импорте решений, содержащих платёжные документы за два налоговых года. Временные авансовые документы за 2027 год могли сохраняться как документы за 2026 год, поэтому группированная выгрузка авансов за текущий 2027 год могла их не показывать. Теперь импорт сохраняет авансы по году, указанному в назначении платежа, а исторические записи исправлены. Обычные документы за 2026 год не изменены. Одинаковое поведение действует для предпринимателей под управлением бухгалтера и для самостоятельного импорта предпринимателем-пользователем.</p>',
    '2026-11-15T00:00:00Z'
)
ON CONFLICT (id) DO NOTHING;
